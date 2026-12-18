package labtest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
)

// The routing the lab routers are set up with: lab1 has static routes, a
// BGP session with lab2 over each family, and a neighbour nobody answers.
const (
	lab1AddressV6 = "fd00:99::1"
	lab2AddressV6 = "fd00:99::2"
	deadNeighbour = "10.99.0.3"
	lab1AS        = "65001"
	lab2AS        = "65002"

	inetRoutes  = "/routes-oper/family[name=inet]"
	inet6Routes = "/routes-oper/family[name=inet6]"
	// staticPrefix has a static route through lab2.
	staticPrefix = "10.99.201.0/24"
	// bothPrefix is announced by lab2 and has a static route of a greater
	// distance.
	bothPrefix = "10.99.102.0/24"
	// lab2PrefixV6 is announced by lab2.
	lab2PrefixV6 = "fd00:99:102::/64"
	// lab1Prefix is announced by lab1.
	lab1Prefix = "10.99.101.0/24"
	// blackholePrefix has a blackhole route nothing depends on.
	blackholePrefix = "10.99.202.0/24"

	established = `"Established"`
)

func route(family, prefix string) string { return family + "/route[prefix=" + prefix + "]" }

func bgpNeighbour(address string) string { return "/bgp-oper/neighbor[address=" + address + "]" }

const (
	ipv4Table = "/bgp-table-oper/family[name=ipv4_unicast]"
	ipv6Table = "/bgp-table-oper/family[name=ipv6_unicast]"
	// ownPeer is the peer of a path to a network originated here.
	ownPeer = "(unspec)"
)

func bgpPath(family, prefix, peer string) string {
	return family + "/prefix[prefix=" + prefix + "]/path[peer=" + peer + "]"
}

func TestLabRoutes(t *testing.T) {
	lab2(t)
	l := start(t)
	if got := l.awaitState(t, route(inetRoutes, staticPrefix)+"/entry[protocol=static]/selected", 60*time.Second); got != `true` {
		t.Errorf("selected of the static route = %s", got)
	}
	selected := 0
	for _, protocol := range []string{"bgp", "static"} {
		entry := route(inetRoutes, bothPrefix) + "/entry[protocol=" + protocol + "]"
		if got := l.awaitState(t, entry+"/distance", 60*time.Second); got == "" {
			t.Errorf("no %s candidate for %s", protocol, bothPrefix)
		}
		if l.getState(t, entry+"/selected") == `true` {
			selected++
		}
	}
	if selected != 1 {
		t.Errorf("%d candidates for %s are selected", selected, bothPrefix)
	}
	if got := l.awaitState(t, route(inet6Routes, lab2PrefixV6)+"/entry[protocol=bgp]/selected", 60*time.Second); got != `true` {
		t.Errorf("selected of the IPv6 route learned by BGP = %s", got)
	}
	var total json.Number
	if err := json.Unmarshal([]byte(l.getState(t, inetRoutes+"/routes-total")), &total); err != nil {
		t.Fatal(err)
	}
	if n, err := total.Int64(); err != nil || n < 6 {
		t.Errorf("routes-total = %s", total)
	}
	if got := l.getState(t, inetRoutes+"/table-omitted"); got != "" {
		t.Errorf("table-omitted = %s", got)
	}
	if log := l.log.String(); strings.Contains(log, "do not fit the model") {
		t.Errorf("values were left out:\n%s", log)
	}
}

func TestLabBGP(t *testing.T) {
	lab2(t)
	l := start(t)
	for _, address := range []string{lab2Address, lab2AddressV6} {
		if got := l.awaitState(t, bgpNeighbour(address)+"/bgp-state", 60*time.Second); got != established {
			t.Errorf("bgp-state of %s = %s", address, got)
		}
	}
	if got := l.getState(t, bgpNeighbour(deadNeighbour)+"/bgp-state"); got == "" || got == established {
		t.Errorf("bgp-state of %s = %q", deadNeighbour, got)
	}
	if got := l.getState(t, bgpNeighbour(lab2Address)+"/family[name=ipv4_unicast]/accepted-prefix-counter"); got != `1` {
		t.Errorf("prefixes accepted from %s = %s", lab2Address, got)
	}
	if got := l.getState(t, "/bgp-oper/family[name=ipv4_unicast]/as"); got != lab1AS {
		t.Errorf("as = %s", got)
	}
	if log := l.log.String(); strings.Contains(log, "do not fit the model") {
		t.Errorf("values were left out:\n%s", log)
	}
}

func TestLabRouteChange(t *testing.T) {
	l := start(t)
	served := route(inetRoutes, blackholePrefix)
	configured := "/vyos/protocols/static/route[name=" + blackholePrefix + "]"
	if got := l.awaitState(t, served+"/entry[protocol=static]/selected", 60*time.Second); got != `true` {
		t.Fatalf("selected of the blackhole route = %s before the test", got)
	}
	config, err := l.get(t, configured)
	if err != nil {
		t.Fatal(err)
	}
	notes := gnmitest.Watch(t, l.client, served)
	next := func() []string {
		t.Helper()
		select {
		case lines := <-notes:
			return lines
		case <-time.After(30 * time.Second):
			t.Fatalf("no notification within 30s\n%s", l.log.String())
			return nil
		}
	}
	l.delete(t, configured)
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		if err := l.update(t, configured, config); err != nil {
			t.Errorf("the route %s is not put back: %v", blackholePrefix, err)
		}
	}
	// Also when the test fails in between.
	defer restore()
	if got := next(); len(got) != 1 || got[0] != "delete "+served {
		t.Errorf("after the delete: %q", got)
	}
	restore()
	got := next()
	if len(got) == 0 {
		t.Fatal("an empty notification after the route is back")
	}
	for _, line := range got {
		if !strings.HasPrefix(line, served+"/") {
			t.Errorf("after the route is back: %q", got)
			break
		}
	}
	if !strings.Contains(l.routerConfig(t), blackholePrefix) {
		t.Errorf("the router has no route %s after the test", blackholePrefix)
	}
}

func TestLabBGPTable(t *testing.T) {
	url2, key2 := lab2(t)
	l := start(t)
	if got := l.awaitState(t, bgpPath(ipv4Table, lab1Prefix, ownPeer)+"/bestpath", 60*time.Second); got != `true` {
		t.Errorf("bestpath of the own network = %s", got)
	}
	l.awaitOneBest(t, bothPrefix, lab2AS, lab2Address, lab2AddressV6)
	if got := l.awaitState(t, bgpPath(ipv6Table, lab2PrefixV6, lab2AddressV6)+"/as-path", 60*time.Second); got != `"`+lab2AS+`"` {
		t.Errorf("as-path of %s from %s = %s", lab2PrefixV6, lab2AddressV6, got)
	}
	for _, family := range []string{ipv4Table, ipv6Table} {
		var served struct {
			Prefix []json.RawMessage `json:"prefix"`
		}
		if err := json.Unmarshal([]byte(l.getState(t, family)), &served); err != nil {
			t.Fatal(err)
		}
		if got := l.number(t, family+"/prefixes-total"); got != int64(len(served.Prefix)) {
			t.Errorf("%s: prefixes-total = %d, %d prefixes served", family, got, len(served.Prefix))
		}
		if got := l.getState(t, family+"/table-omitted"); got != "" {
			t.Errorf("%s: table-omitted = %s", family, got)
		}
	}
	l.noMisfit(t)

	l2 := startAt(t, url2, key2)
	l2.awaitOneBest(t, lab1Prefix, lab1AS, lab1Address, lab1AddressV6)
	l2.noMisfit(t)
}

// awaitOneBest waits for the paths of the IPv4 prefix from the peers, each
// with the AS path as, and checks that one of them is best. Which one is best
// depends on which session came up first.
func (l *lab) awaitOneBest(t *testing.T, prefix, as string, peers ...string) {
	t.Helper()
	best := 0
	for _, peer := range peers {
		path := bgpPath(ipv4Table, prefix, peer)
		if got := l.awaitState(t, path+"/as-path", 60*time.Second); got != `"`+as+`"` {
			t.Errorf("as-path of %s from %s = %s", prefix, peer, got)
		}
		if l.getState(t, path+"/bestpath") == `true` {
			best++
		}
	}
	if best != 1 {
		t.Errorf("%d paths of %s are best", best, prefix)
	}
}
