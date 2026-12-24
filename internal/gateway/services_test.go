package gateway

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

// allModels are the models the gateway serves, in its order.
const allModels = "vyos vyos-interfaces-oper vyos-neighbors-oper vyos-lldp-oper vyos-routes-oper vyos-bgp-oper vyos-system-oper vyos-ipsec-oper vyos-dhcp-oper vyos-bgp-table-oper vyos-wireguard-oper vyos-gnmi-gateway vyos-gnmi-gateway-oper"

// The queries of IPsec and DHCP that the tests count.
const (
	connectionsIPsecQuery = "ShowConnectionsIpsec"
	poolsDHCPQuery        = "ShowServerPoolStatisticsDhcp"
)

// servicesGateway runs a gateway against a router that answers the queries
// of every area with the made-up answers.
func servicesGateway(t *testing.T) (*gateway, *vyosfake.Router) {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	return startGateway(t, router), router
}

func (g *gateway) models() string {
	g.t.Helper()
	caps, err := g.client.Capabilities(g.t.Context(), &gpb.CapabilityRequest{})
	if err != nil {
		g.t.Fatal(err)
	}
	var models []string
	for _, m := range caps.SupportedModels {
		models = append(models, m.Name)
	}
	return strings.Join(models, " ")
}

// awaitAll waits for the value of each path.
func (g *gateway) awaitAll(want map[string]string) {
	g.t.Helper()
	for path, value := range want {
		if got := g.await(path, gpb.GetRequest_STATE, 5*time.Second); got != value {
			g.t.Errorf("%s = %s, want %s", path, got, value)
		}
	}
}

func (g *gateway) noComplaint() {
	g.t.Helper()
	if log := g.log.String(); strings.Contains(log, "level=WARN msg=\"cannot read the state\"") || strings.Contains(log, "do not fit the model") {
		g.t.Errorf("log:\n%s", log)
	}
}

func TestSystemState(t *testing.T) {
	g, _ := servicesGateway(t)
	g.awaitAll(map[string]string{
		"/system-oper/version/version":        `"2026.11.26-0016-rolling"`,
		"/system-oper/memory/total":           `18446744073709551615`,
		"/system-oper/load-average/one":       `0.11`,
		"/system-oper/cpu/model":              `["CPU A","CPU B"]`,
		"/system-oper/storage/use-percentage": `10`,
	})
	// 1d 2h 3m 4s before now.
	boot, err := strconv.ParseInt(g.get("/system-oper/boot-time", gpb.GetRequest_STATE), 10, 64)
	if want := time.Now().Unix() - 93784; err != nil || boot < want-5 || boot > want+1 {
		t.Errorf("boot-time = %d (%v), want about %d", boot, err, want)
	}
	g.noComplaint()
}

func TestIPsecState(t *testing.T) {
	g, router := servicesGateway(t)
	if got := g.models(); got != allModels {
		t.Errorf("models: %s, want %s", got, allModels)
	}
	g.awaitAll(map[string]string{
		"/ipsec-oper/connection[name=SITE-B]/state":                             `"up"`,
		"/ipsec-oper/connection[name=DEAD]/state":                               `"down"`,
		"/ipsec-oper/connection[name=SITE-B]/child[name=SITE-B-tunnel-1]/state": `"up"`,
		"/ipsec-oper/sa[unique-id=10]/remote-host":                              `"198.51.100.2"`,
		"/ipsec-oper/sa[unique-id=10]/initiator":                                `true`,
		"/ipsec-oper/sa[unique-id=10]/child-sa[unique-id=3]/counters/bytes-in":  `18446744073709551615`,
		"/ipsec-oper/sa[unique-id=9]/remote-eap-id":                             `"alice"`,
		"/ipsec-oper/sa[unique-id=9]/remote-vip":                                `["192.0.2.130"]`,
	})

	// The remote-access session ends.
	const session = "/ipsec-oper/sa[unique-id=9]"
	notes := gnmitest.Watch(t, g.client, "/ipsec-oper/sa")
	router.SetQuery("ShowSaIpsec", "", `[`+statetest.IPsecSAUp+`,`+statetest.IPsecSAConnecting+`]`)
	deleteSession := "delete " + session
	for _, line := range awaitLines(t, g, notes, func(got []string) bool { return slices.Contains(got, deleteSession) }) {
		switch {
		case line == deleteSession:
		// The fake's SAs do not age, so their times move with the clock.
		case strings.Contains(line, "/established-at") || strings.Contains(line, "/installed-at"):
		default:
			t.Errorf("notification %q", line)
		}
	}
	if got := g.get(session+"/state", gpb.GetRequest_STATE); got != "NotFound" {
		t.Errorf("the SA that is gone: %s", got)
	}
	g.noComplaint()
}

func TestDHCPState(t *testing.T) {
	g, _ := servicesGateway(t)
	g.awaitAll(map[string]string{
		"/dhcp-oper/family[name=inet]/lease[ip=192.0.2.100]/mac":                  `"00:00:5e:00:53:10"`,
		"/dhcp-oper/family[name=inet]/lease[ip=192.0.2.100]/end":                  `1795986400`,
		"/dhcp-oper/family[name=inet]/pool[name=LAN]/leases":                      `2`,
		"/dhcp-oper/family[name=inet]/static-mapping[name=printer]/ip":            `"192.0.2.50"`,
		"/dhcp-oper/family[name=inet6]/lease[ip=2001:db8::100]/type":              `"IA_NA"`,
		"/dhcp-oper/family[name=inet6]/lease[ip=2001:db8:100::/56]/type":          `"IA_PD"`,
		"/dhcp-oper/family[name=inet6]/static-mapping[name=printer]/ip-addresses": `["2001:db8::50"]`,
	})
	g.noComplaint()
}

func TestServicesNotConfigured(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	const unconfigured = "UnconfiguredSubsystem"
	router.SetQueryError(connectionsIPsecQuery, "", unconfigured, "IPsec not initialized")
	router.SetQueryError("ShowSaIpsec", "", unconfigured, "IPsec not initialized")
	router.SetQueryError(poolsDHCPQuery, inetArgs, unconfigured, "DHCP server is not configured")
	router.SetQueryError(poolsDHCPQuery, "family: inet6", unconfigured, "DHCPv6 server is not configured")
	g := startGateway(t, router)
	if got := g.models(); got != allModels {
		t.Errorf("models: %s, want %s", got, allModels)
	}
	g.awaitAll(map[string]string{
		"/ipsec-oper":                  `{}`,
		"/dhcp-oper":                   `{}`,
		"/system-oper/version/version": `"2026.11.26-0016-rolling"`,
	})
	if got := g.get("/ipsec-oper/sa[unique-id=10]/state", gpb.GetRequest_STATE); got != "NotFound" {
		t.Errorf("an SA without IPsec: %s", got)
	}
	// Three more polls of IPsec and one of DHCP, complete.
	ipsec, dhcp := router.Asked(connectionsIPsecQuery, ""), router.Asked(poolsDHCPQuery, inetArgs)
	router.AwaitAsked(connectionsIPsecQuery, "", ipsec+4)
	router.AwaitAsked(poolsDHCPQuery, inetArgs, dhcp+2)
	log := g.log.String()
	for _, said := range []string{"ipsec is not configured on the router", "dhcp is not configured on the router"} {
		if n := strings.Count(log, said); n != 1 {
			t.Errorf("%d records of %q:\n%s", n, said, log)
		}
	}
	g.noComplaint()
}

// brokenLeases is a router with a DHCP server for inet alone whose lease
// query fails as that of VyOS 2026.11.26-0016-rolling does with a lease.
func brokenLeases(t *testing.T) *vyosfake.Router {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	router.SetQueryError(poolsDHCPQuery, "family: inet6", "UnconfiguredSubsystem", "DHCPv6 server is not configured")
	router.SetQueryStatus("ShowServerLeasesDhcp", "family: inet, state: all, origin: local", http.StatusInternalServerError, "Traceback")
	return router
}

// The leases are read from the text of the router's command when its query
// fails.
func TestDHCPStateLeasesShown(t *testing.T) {
	router := brokenLeases(t)
	router.SetShow("dhcp server leases", statetest.DHCPLeaseTable)
	g := startGateway(t, router)
	const lease = "/dhcp-oper/family[name=inet]/lease[ip=192.0.2.100]"
	g.awaitAll(map[string]string{
		lease + "/mac":      `"00:00:5e:00:53:10"`,
		lease + "/hostname": `"host-a"`,
		lease + "/pool":     `"LAN"`,
		"/dhcp-oper/family[name=inet]/pool[name=LAN]/leases": `2`,
	})
	end, err := strconv.ParseInt(g.get(lease+"/end", gpb.GetRequest_STATE), 10, 64)
	if want := time.Now().Unix() + 23*3600; err != nil || end < want-10 || end > want+1 {
		t.Errorf("end = %d (%v), want about %d", end, err, want)
	}
	if got := g.get("/dhcp-oper/family[name=inet]/leases-omitted", gpb.GetRequest_STATE); got != "NotFound" {
		t.Errorf("leases-omitted = %s", got)
	}
	if router.Configures() != 0 {
		t.Errorf("%d changes asked of the router", router.Configures())
	}
	g.noComplaint()
}

// One family of DHCP alone is served; a router that lists its leases
// neither way is served as such and said once.
func TestDHCPStateLeasesFail(t *testing.T) {
	router := brokenLeases(t)
	g := startGateway(t, router)
	g.awaitAll(map[string]string{
		"/dhcp-oper/family[name=inet]/leases-omitted":                  `true`,
		"/dhcp-oper/family[name=inet]/pool[name=LAN]/leases":           `2`,
		"/dhcp-oper/family[name=inet]/static-mapping[name=printer]/ip": `"192.0.2.50"`,
	})
	for _, absent := range []string{"/dhcp-oper/family[name=inet]/lease[ip=192.0.2.100]/mac", "/dhcp-oper/family[name=inet6]/name"} {
		if got := g.get(absent, gpb.GetRequest_STATE); got != "NotFound" {
			t.Errorf("%s = %s", absent, got)
		}
	}
	// One more poll of DHCP, complete.
	router.AwaitAsked(poolsDHCPQuery, inetArgs, router.Asked(poolsDHCPQuery, inetArgs)+2)
	log := g.log.String()
	if n := strings.Count(log, "the router fails to list the DHCP leases of family inet"); n != 1 {
		t.Errorf("%d records of the leases left out:\n%s", n, log)
	}
	g.noComplaint()
}

// The peers are read from the text of the router's command, and served
// without a change of the router.
func TestWireGuardState(t *testing.T) {
	g, router := servicesGateway(t)
	const peer = "/wireguard-oper/interface[name=wg0]/peer[name=laptop]"
	g.awaitAll(map[string]string{
		peer + "/public-key":       `"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="`,
		peer + "/endpoint-address": `"198.51.100.7"`,
		peer + "/endpoint-port":    `40123`,
		peer + "/rx-bytes":         `3145728`,
		peer + "/tx-bytes":         `532`,
		peer + "/allowed-ips":      `["10.0.0.2/32","fd00::2/128"]`,
	})
	handshake, err := strconv.ParseInt(g.get(peer+"/latest-handshake", gpb.GetRequest_STATE), 10, 64)
	if want := time.Now().Unix() - 65; err != nil || handshake < want-2 || handshake > want+1 {
		t.Errorf("latest-handshake = %d (%v), want about %d", handshake, err, want)
	}
	if router.Configures() != 0 {
		t.Errorf("%d changes asked of the router", router.Configures())
	}
	g.noComplaint()
}
