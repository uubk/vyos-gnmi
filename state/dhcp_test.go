package state

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	dhcpInet  = "family: inet"
	dhcpInet6 = "family: inet6"
)

// dhcpStub answers the queries of both families with the made-up answers.
func dhcpStub() *stubQuerier {
	return (&stubQuerier{}).
		set(queryPoolsDhcp, dhcpInet, statetest.DHCPPools).
		set(queryLeasesDhcp, dhcpInet+leaseArgs, statetest.DHCPLeases).
		set(queryStaticDhcp, dhcpInet, statetest.DHCPStatic).
		set(queryPoolsDhcp, dhcpInet6, statetest.DHCPPools6).
		set(queryLeasesDhcp, dhcpInet6+leaseArgs, statetest.DHCPLeases6).
		set(queryStaticDhcp, dhcpInet6, statetest.DHCPStatic6)
}

// dhcpOne answers the queries of inet with the given answers; inet6 is not
// configured.
func dhcpOne(pools, leases, static string) *stubQuerier {
	return (&stubQuerier{}).
		set(queryPoolsDhcp, dhcpInet, pools).
		set(queryLeasesDhcp, dhcpInet+leaseArgs, leases).
		set(queryStaticDhcp, dhcpInet, static).
		fail(queryPoolsDhcp, dhcpInet6, dhcpUnconfigured("DHCPv6 server is not configured"))
}

func dhcpUnconfigured(message string) error {
	return &vyosapi.QueryError{Query: queryPoolsDhcp, Name: "UnconfiguredSubsystem", Unconfigured: true, Message: message}
}

// The lab router without leases answers the lease query; with lab2's
// leases the query fails and the leases are in what its commands print.
func TestDHCPLab(t *testing.T) {
	idle, leased := &stubQuerier{}, &stubQuerier{}
	for _, family := range families {
		args := "family: " + family
		for _, q := range []*stubQuerier{idle, leased} {
			q.set(queryPoolsDhcp, args, recorded(t, "dhcp-pools-"+family+".json", queryPoolsDhcp))
			q.set(queryStaticDhcp, args, recorded(t, "dhcp-static-"+family+".json", queryStaticDhcp))
		}
		idle.set(queryLeasesDhcp, args+leaseArgs, recorded(t, "dhcp-leases-"+family+".json", queryLeasesDhcp))
		leased.fail(queryLeasesDhcp, args+leaseArgs, broken)
		leased.shows(leaseShow[family], shown(t, "dhcp-leases-"+family+"-show.json"))
	}
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), idle, nil)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "lease"), ``},
		{statePath(dhcpSchema, "family=inet", "leases-omitted"), ``},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "ip"), `"10.99.10.50"`},
	})
	tree = readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), leased, nil)
	golden(t, tree, "dhcp.gnmi.json")
}

func TestDHCP(t *testing.T) {
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpStub(), nil)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "size"), `100`},
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "leases"), `2`},
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "available"), `98`},
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "use-percentage"), `2`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "state"), `"active"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "pool"), `"LAN"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "domain"), `"example.net"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "origin"), `"local"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "hostname"), `"host-a"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "mac"), `"00:00:5e:00:53:10"`},
		// The router's floats, as whole seconds.
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "start"), `1795900000`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "end"), `1795986400`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "start"), `1795800000`},
		// "-" and null are no value.
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "hostname"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "mac"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "end"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "domain"), ``},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "ip"), `"192.0.2.50"`},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "mac"), `"00:00:5e:00:53:50"`},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "pool"), `"LAN"`},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "subnet"), `"192.0.2.0/24"`},
		{statePath(dhcpSchema, "family=inet6", "pool=LAN6", "size"), `256`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "type"), `"IA_NA"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "duid"), `"00:04:00:00:00:00:00:00:40:00:80:00:00:00:00:00:00:02"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "last-communication"), `1795900000`},
		// A delegated prefix is keyed with its length.
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8:100::/56", "type"), `"IA_PD"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8:100::/56", "hostname"), `"cpe"`},
		{statePath(dhcpSchema, "family=inet6", "static-mapping=printer", "ip"), ``},
		{statePath(dhcpSchema, "family=inet6", "static-mapping=printer", "mac"), ``},
		{statePath(dhcpSchema, "family=inet6", "static-mapping=printer", "duid"), `"00:01:00:01:2f:00:00:01:02:00:00:00:00:50"`},
		{statePath(dhcpSchema, "family=inet6", "static-mapping=printer", "ip-addresses"), `["2001:db8::50"]`},
		{statePath(dhcpSchema, "family=inet6", "static-mapping=printer", "prefixes"), `["2001:db8:200::/56"]`},
	})
	for _, absent := range []string{"remaining", "boot", "option", "next-server", "client-classes"} {
		if strings.Contains(plain(tree), absent) {
			t.Errorf("the tree holds %s: %s", absent, plain(tree))
		}
	}
}

func TestDHCPOneFamily(t *testing.T) {
	q := dhcpOne(statetest.DHCPPools, statetest.DHCPLeases, statetest.DHCPStatic)
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "size"), `100`},
		{statePath(dhcpSchema, "family=inet6"), ``},
	})
	// Nothing more is asked about the family that is not configured.
	want := []string{
		call(queryPoolsDhcp, dhcpInet), call(queryLeasesDhcp, dhcpInet+leaseArgs), call(queryStaticDhcp, dhcpInet),
		call(queryPoolsDhcp, dhcpInet6),
	}
	if !reflect.DeepEqual(q.calls, want) {
		t.Errorf("queries %q, want %q", q.calls, want)
	}
	// The other way round.
	q = (&stubQuerier{}).
		fail(queryPoolsDhcp, dhcpInet, dhcpUnconfigured("DHCP server is not configured")).
		set(queryPoolsDhcp, dhcpInet6, statetest.DHCPPools6).
		set(queryLeasesDhcp, dhcpInet6+leaseArgs, statetest.DHCPLeases6).
		set(queryStaticDhcp, dhcpInet6, statetest.DHCPStatic6)
	tree = readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet"), ``},
		{statePath(dhcpSchema, "family=inet6", "pool=LAN6", "size"), `256`},
	})
}

func TestDHCPUnconfigured(t *testing.T) {
	q := (&stubQuerier{}).
		fail(queryPoolsDhcp, dhcpInet, dhcpUnconfigured("DHCP server is not configured")).
		fail(queryPoolsDhcp, dhcpInet6, dhcpUnconfigured("DHCPv6 server is not configured"))
	_, _, err := dhcp(Options{}).Read(context.Background(), q, nil)
	if !errors.Is(err, errUnconfigured) || len(q.calls) != 2 {
		t.Errorf("err = %v after %q", err, q.calls)
	}
}

func TestDHCPUnavailable(t *testing.T) {
	unavailable := &vyosapi.QueryError{Query: queryPoolsDhcp, Name: "DataUnavailable", Message: "Cannot fetch DHCP server configuration"}
	down := errors.New("router down")
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"pools unavailable", dhcpStub().fail(queryPoolsDhcp, dhcpInet, unavailable)},
		{"pools of inet6 unavailable", dhcpStub().fail(queryPoolsDhcp, dhcpInet6, unavailable)},
		{"one unconfigured, one unavailable", dhcpStub().fail(queryPoolsDhcp, dhcpInet, dhcpUnconfigured("no")).fail(queryPoolsDhcp, dhcpInet6, unavailable)},
		{"leases unavailable", dhcpStub().fail(queryLeasesDhcp, dhcpInet+leaseArgs, unavailable)},
		{"static mappings unavailable", dhcpStub().fail(queryStaticDhcp, dhcpInet6, unavailable)},
		{"leases unconfigured after the pools answered", dhcpStub().fail(queryLeasesDhcp, dhcpInet+leaseArgs, dhcpUnconfigured("gone"))},
		{"static mappings unconfigured after the pools answered", dhcpStub().fail(queryStaticDhcp, dhcpInet6, dhcpUnconfigured("gone"))},
		{"the router down", dhcpStub().fail(queryLeasesDhcp, dhcpInet+leaseArgs, down)},
		{"leases refused", dhcpStub().fail(queryLeasesDhcp, dhcpInet+leaseArgs, &vyosapi.Error{Status: http.StatusUnauthorized})},
		{"pools are no list", dhcpStub().set(queryPoolsDhcp, dhcpInet, `{}`)},
		{"leases are no list", dhcpStub().set(queryLeasesDhcp, dhcpInet+leaseArgs, `7`)},
		{"static mappings are no list", dhcpStub().set(queryStaticDhcp, dhcpInet, `"x"`)},
	} {
		_, _, err := dhcp(Options{}).Read(context.Background(), c.q, nil)
		var qe *vyosapi.QueryError
		if err == nil || errors.Is(err, errUnconfigured) || errors.As(err, &qe) && qe.Unconfigured {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

// ShowServerLeasesDhcp of VyOS 2026.11.26-0016-rolling answers HTTP 500
// when it has a lease to list; here the show command fails as well.
func TestDHCPLeasesFail(t *testing.T) {
	q := dhcpStub().fail(queryLeasesDhcp, dhcpInet+leaseArgs, broken).
		failShow(leaseShow["inet"], &vyosapi.Error{Status: http.StatusBadRequest, Message: "Invalid command"})
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "leases-omitted"), `true`},
		{statePath(dhcpSchema, "family=inet", "lease"), ``},
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "leases"), `2`},
		{statePath(dhcpSchema, "family=inet", "static-mapping=printer", "ip"), `"192.0.2.50"`},
		{statePath(dhcpSchema, "family=inet6", "leases-omitted"), ``},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "type"), `"IA_NA"`},
	})
	area := dhcp(Options{})
	if got, want := area.Notes(tree), []string{"the router fails to list the DHCP leases of family inet"}; !slices.Equal(got, want) {
		t.Errorf("notes %q, want %q", got, want)
	}
	// Leases that are listed: nothing to note.
	listed := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpStub(), nil)
	if got := area.Notes(listed); len(got) > 0 {
		t.Errorf("notes %q", got)
	}
	if got := value(t, listed, statePath(dhcpSchema, "family=inet", "leases-omitted")...); got != "" {
		t.Errorf("leases-omitted = %s with leases listed", got)
	}
}

func TestDHCPOdd(t *testing.T) {
	pools := `[7,{"size":1},{"pool":"A","size":"many","leases":3},{"pool":"A","size":5}]`
	leases := `["x",
		{"state":"active","mac":"00:00:5e:00:53:01"},
		{"ip":"192.0.2.7","state":"active","start":"yesterday","end":-5,"hostname":7,"remaining":"1:00:00"},
		{"ip":"192.0.2.7","state":"expired"},
		{"ip":"192.0.2.8","start":1795900000,"end":"1795903600"}]`
	static := `[null,
		{"pool":"A","ip":"192.0.2.50"},
		{"hostname":"b","pool":"A","ip":"192.0.2.51","mac":null,"ip_addresses":7},
		{"hostname":"a","pool":"A","ip":"192.0.2.52"},
		{"hostname":"a","pool":"B","ip":"192.0.2.53"},
		{"hostname":"a","pool":"C"}]`
	want := []string{
		"ShowServerPoolStatisticsDhcp(family: inet) entry 0",
		"family inet pool without name",
		"family inet pool A size",
		"family inet pool A (again)",
		"ShowServerLeasesDhcp(family: inet, state: all, origin: local) entry 0",
		"family inet lease without ip",
		"family inet lease 192.0.2.7 start",
		"family inet lease 192.0.2.7 end",
		"family inet lease 192.0.2.7 (again)",
		"ShowServerStaticMappingsDhcp(family: inet) entry 0",
		"family inet static-mapping without name",
		"family inet static-mapping b ip-addresses",
	}
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpOne(pools, leases, static), nil, want...)
	const doc = `{"dhcp-oper":{"family":[{"name":"inet",` +
		`"pool":[{"name":"A","leases":3}],` +
		`"lease":[{"ip":"192.0.2.7","state":"active","hostname":"7"},{"ip":"192.0.2.8","start":1795900000,"end":1795903600}],` +
		`"static-mapping":[{"name":"a","pool":"A","ip":"192.0.2.52"},{"name":"a-2","pool":"B","ip":"192.0.2.53"},{"name":"a-3","pool":"C"},{"name":"b","pool":"A","ip":"192.0.2.51"}]}]}}`
	if got := plain(tree); got != doc {
		t.Errorf("got  %s\nwant %s", got, doc)
	}
	// A server without pools, leases or mappings.
	tree = readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpOne(`[]`, `[]`, `[]`), nil)
	if got := plain(tree); got != `{"dhcp-oper":{"family":[{"name":"inet"}]}}` {
		t.Errorf("an empty server: %s", got)
	}
}

// A range of IPv6 addresses is larger than 32 bits hold; a whole /64 is
// larger than 64 bits hold.
func TestDHCPLargePool(t *testing.T) {
	pools := `[{"pool":"WIDE","size":4294967296,"leases":4294967295,"available":1,"use_percentage":100},{"pool":"WHOLE","size":18446744073709551616,"leases":2,"available":18446744073709551614,"use_percentage":0}]`
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpOne(pools, `[]`, `[]`), nil, "family inet pool WHOLE size")
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "pool=WIDE", "size"), `4294967296`},
		{statePath(dhcpSchema, "family=inet", "pool=WIDE", "leases"), `4294967295`},
		{statePath(dhcpSchema, "family=inet", "pool=WIDE", "use-percentage"), `100`},
		{statePath(dhcpSchema, "family=inet", "pool=WHOLE", "size"), ``},
		{statePath(dhcpSchema, "family=inet", "pool=WHOLE", "available"), `18446744073709551614`},
	})
}

func TestDHCPOrder(t *testing.T) {
	lease := func(ip string) string { return `{"ip":"` + ip + `"}` }
	pools := `[{"pool":"b"},{"pool":"a"},{"pool":"C"}]`
	leases := `[` + strings.Join([]string{
		lease("192.0.2.100"), lease("2001:db8:2::/48"), lease("192.0.2.20"), lease("2001:db8::10"),
		lease("2001:db8:1::/56"), lease("2001:db8::9"), lease("2001:db8:1::/48"), lease("odd"),
	}, ",") + `]`
	static := `[{"hostname":"z"},{"hostname":"m"},{"hostname":"m"},{"hostname":"A"}]`
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), dhcpOne(pools, leases, static), nil)
	const want = `{"dhcp-oper":{"family":[{"name":"inet",` +
		`"pool":[{"name":"C"},{"name":"a"},{"name":"b"}],` +
		`"lease":[{"ip":"192.0.2.20"},{"ip":"192.0.2.100"},{"ip":"2001:db8::9"},{"ip":"2001:db8::10"},` +
		`{"ip":"2001:db8:1::/48"},{"ip":"2001:db8:1::/56"},{"ip":"2001:db8:2::/48"},{"ip":"odd"}],` +
		`"static-mapping":[{"name":"A"},{"name":"m"},{"name":"m-2"},{"name":"z"}]}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
