package state

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
)

const (
	bgpTableQuery = "ShowBgp"
	bgpInetArgs   = "family: inet, family_modifier: unicast"
	bgpInet6Args  = "family: inet6, family_modifier: unicast"

	inetFamily  = "ipv4_unicast"
	inet6Family = "ipv6_unicast"
	// The families' entries in a path.
	inetEntry  = "family=" + inetFamily
	inet6Entry = "family=" + inet6Family
)

func bgpTableNote(family string) string {
	return "the BGP table of family " + family + " has more prefixes than the limit and is not read"
}

// tableSummary is a summary of the two families with their numbers of
// prefixes.
func tableSummary(inet, inet6 int) string {
	return fmt.Sprintf(`{"%s":{"as":64496,"rib_count":%d},"%s":{"as":64496,"rib_count":%d}}`, inetFamily, inet, inet6Family, inet6)
}

func bgpTableStub(summary, inet, inet6 string) *stubQuerier {
	return (&stubQuerier{}).set(bgpSummaryQuery, "", summary).
		set(bgpTableQuery, bgpInetArgs, inet).set(bgpTableQuery, bgpInet6Args, inet6)
}

func TestBGPTableLab(t *testing.T) {
	q := bgpTableStub(recorded(t, "bgp-summary.json", bgpSummaryQuery),
		recorded(t, "bgp-table-inet.json", bgpTableQuery), recorded(t, "bgp-table-inet6.json", bgpTableQuery))
	tree := readArea(t, bgpTable(Options{MaxBGPPrefixes: 10000}), q, nil)
	golden(t, tree, "bgp-table.gnmi.json")
	own, learned := "prefix=10.99.101.0/24", "prefix=10.99.102.0/24"
	v6 := []string{inet6Entry, "prefix=fd00:99:102::/64", "path=fd00:99::2"}
	checkValues(t, tree, []leafWant{
		{statePath(bgpTableSchema, inetEntry, "prefixes-total"), `2`},
		{statePath(bgpTableSchema, inetEntry, "table-omitted"), ``},
		{statePath(bgpTableSchema, inetEntry, own, "path=(unspec)", "bestpath"), `true`},
		{statePath(bgpTableSchema, inetEntry, own, "path=(unspec)", "weight"), `32768`},
		{statePath(bgpTableSchema, inetEntry, own, "path=(unspec)", "as-path"), ``},
		{statePath(bgpTableSchema, inetEntry, own, "path=(unspec)", "next-hop=0", "hostname"), `"lab1"`},
		{statePath(bgpTableSchema, inetEntry, learned, "path=10.99.0.2", "as-path"), `"65002"`},
		{statePath(bgpTableSchema, inetEntry, learned, "path=fd00:99::2", "as-path"), `"65002"`},
		{statePath(bgpTableSchema, inetEntry, learned, "path=fd00:99::2", "next-hop=0", "afi"), `"ipv4"`},
		{statePath(bgpTableSchema, inet6Entry, "prefixes-total"), `2`},
		{statePath(bgpTableSchema, append(v6, "next-hop=0", "scope")...), `"global"`},
		{statePath(bgpTableSchema, append(v6, "next-hop=0", "link-local-only")...), `false`},
		{statePath(bgpTableSchema, append(v6, "next-hop=0", "used")...), ``},
		{statePath(bgpTableSchema, append(v6, "next-hop=1", "scope")...), `"link-local"`},
		{statePath(bgpTableSchema, append(v6, "next-hop=1", "used")...), `true`},
	})
	best := 0
	for _, peer := range []string{"10.99.0.2", "fd00:99::2"} {
		if value(t, tree, statePath(bgpTableSchema, inetEntry, learned, "path="+peer, "bestpath")...) == `true` {
			best++
		}
	}
	if best != 1 {
		t.Errorf("%d best paths of %s, want 1", best, learned)
	}
	text := plain(tree)
	for _, left := range []string{"version", "prefix-len", "network", "length", "route-key", "peer-id"} {
		if strings.Contains(text, left) {
			t.Errorf("%s is served: %s", left, text)
		}
	}
}

// The policy record: a local preference, and a path that is not valid.
// The summary is made up to fit it: three prefixes and an empty inet6.
func TestBGPTablePolicy(t *testing.T) {
	q := bgpTableStub(tableSummary(3, 0), recorded(t, "bgp-table-policy-inet.json", bgpTableQuery), `[]`)
	tree := readArea(t, bgpTable(Options{MaxBGPPrefixes: 10000}), q, nil)
	invalid := []string{inetEntry, "prefix=10.99.103.0/24", "path=10.99.0.2"}
	checkValues(t, tree, []leafWant{
		{statePath(bgpTableSchema, inetEntry, "prefix=10.99.102.0/24", "path=10.99.0.2", "loc-prf"), `200`},
		{statePath(bgpTableSchema, inetEntry, "prefix=10.99.102.0/24", "path=10.99.0.2", "selection-reason"), `"Local Pref"`},
		{statePath(bgpTableSchema, inetEntry, "prefix=10.99.102.0/24", "path=fd00:99::2", "loc-prf"), ``},
		{statePath(bgpTableSchema, append(invalid, "valid")...), ``},
		{statePath(bgpTableSchema, append(invalid, "bestpath")...), ``},
		{statePath(bgpTableSchema, append(invalid, "loc-prf")...), `200`},
		{statePath(bgpTableSchema, append(invalid, "next-hop=0", "used")...), `true`},
		{statePath(bgpTableSchema, inetEntry, "prefix=10.99.103.0/24", "path=fd00:99::2", "valid"), `true`},
	})
}

func TestBGPTableCap(t *testing.T) {
	for _, c := range []struct {
		name        string
		limit       int
		inet, inet6 int // numbers of prefixes in the summary
		omit, omit6 bool
		notes       []string
	}{
		{name: "at the limit", limit: 3, inet: 3, inet6: 1},
		{name: "over the limit", limit: 2, inet: 3, inet6: 1, omit: true, notes: []string{bgpTableNote(inetFamily)}},
		{name: "both over the limit", limit: 1, inet: 3, inet6: 2, omit: true, omit6: true,
			notes: []string{bgpTableNote(inetFamily), bgpTableNote(inet6Family)}},
		// No table is read by choice: nothing to note.
		{name: "no table at all", limit: 0, inet: 1, inet6: 1, omit: true, omit6: true},
	} {
		q := bgpTableStub(tableSummary(c.inet, c.inet6), statetest.BGPTableInet, statetest.BGPTableInet6)
		tree := readArea(t, bgpTable(Options{MaxBGPPrefixes: c.limit}), q, nil)
		if notes := bgpTable(Options{MaxBGPPrefixes: c.limit}).Notes(tree); !reflect.DeepEqual(notes, c.notes) {
			t.Errorf("%s: notes %q", c.name, notes)
		}
		for _, f := range []struct {
			family, args string
			total        int
			omitted      bool
		}{{inetFamily, bgpInetArgs, c.inet, c.omit}, {inet6Family, bgpInet6Args, c.inet6, c.omit6}} {
			asked := slices.Contains(q.calls, call(bgpTableQuery, f.args))
			omitted := value(t, tree, statePath(bgpTableSchema, "family="+f.family, "table-omitted")...)
			prefixes := strings.Contains(value(t, tree, statePath(bgpTableSchema, "family="+f.family)...), `"prefix":`)
			if asked == f.omitted || prefixes == f.omitted || (omitted == `true`) != f.omitted {
				t.Errorf("%s: %s asked %v, prefixes %v, table-omitted %q", c.name, f.family, asked, prefixes, omitted)
			}
			if got := value(t, tree, statePath(bgpTableSchema, "family="+f.family, "prefixes-total")...); got != fmt.Sprint(f.total) {
				t.Errorf("%s: %s prefixes-total = %s", c.name, f.family, got)
			}
		}
	}
}

func TestBGPTableUnconfigured(t *testing.T) {
	q := bgpTableStub(recorded(t, "bgp-summary-unconfigured.json", bgpSummaryQuery), `[]`, `[]`)
	_, _, err := bgpTable(Options{MaxBGPPrefixes: 10000}).Read(context.Background(), q, nil)
	if !errors.Is(err, errUnconfigured) {
		t.Errorf("err = %v", err)
	}
	if want := []string{call(bgpSummaryQuery, "")}; !reflect.DeepEqual(q.calls, want) {
		t.Errorf("asked %q", q.calls)
	}
}

// A family the router has no prefixes of is asked like any other: ShowBgp
// of VyOS 2026.11.26-0016-rolling answers [] for it.
func TestBGPTableEmptyFamily(t *testing.T) {
	q := bgpTableStub(tableSummary(3, 0), statetest.BGPTableInet, `[]`)
	tree := readArea(t, bgpTable(Options{MaxBGPPrefixes: 10000}), q, nil)
	checkValues(t, tree, []leafWant{
		{statePath(bgpTableSchema, inet6Entry, "prefixes-total"), `0`},
		{statePath(bgpTableSchema, inet6Entry, "table-omitted"), ``},
	})
	if family := value(t, tree, statePath(bgpTableSchema, inet6Entry)...); strings.Contains(family, `"prefix":`) {
		t.Errorf("prefixes of the empty family: %s", family)
	}
	if !slices.Contains(q.calls, call(bgpTableQuery, bgpInet6Args)) {
		t.Errorf("the empty family's table is not asked: %q", q.calls)
	}
}

func TestBGPTableOdd(t *testing.T) {
	const where = "family " + inetFamily + " prefix "
	path := func(prefix, peer, rest string) string {
		return `{"route_key":"` + prefix + `","peer_id":"` + peer + `","path":"64497"` + rest + `}`
	}
	for _, c := range []struct {
		name    string
		summary string
		table   string // of inet
		skipped []string
		err     string // part of the error, "" for none
		values  []leafWant
	}{
		{name: "a family without arguments",
			summary: strings.TrimSuffix(tableSummary(1, 0), `}`) + `,"l2vpn_evpn":{"rib_count":4}}`,
			table:   `[` + path("192.0.2.0/24", "192.0.2.2", "") + `]`,
			values: []leafWant{
				{statePath(bgpTableSchema, "family=l2vpn_evpn", "prefixes-total"), ``},
				{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "as-path"), `"64497"`},
			}},
		{name: "a family without rib_count", summary: `{"ipv4_unicast":{"as":64496}}`, table: `[]`, err: "ShowSummaryBgp"},
		{name: "a rib_count that is no number", summary: `{"ipv4_unicast":{"rib_count":"many"}}`, table: `[]`, err: "ShowSummaryBgp"},
		{name: "a family that is no object", summary: `{"ipv4_unicast":7,"ipv6_unicast":{"rib_count":0}}`, table: `[]`,
			skipped: []string{"family " + inetFamily},
			values: []leafWant{
				{statePath(bgpTableSchema, inetEntry), ``},
				{statePath(bgpTableSchema, inet6Entry, "prefixes-total"), `0`},
			}},
		{name: "a summary that is no object", summary: `[]`, table: `[]`, err: "ShowSummaryBgp"},
		{name: "a path without route_key",
			table:   `[{"peer_id":"192.0.2.2"},` + path("192.0.2.0/24", "192.0.2.2", "") + `]`,
			skipped: []string{where + "without route_key"},
			values:  []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "as-path"), `"64497"`}}},
		{name: "a path without peer_id",
			table:   `[{"route_key":"192.0.2.0/24"},` + path("192.0.2.0/24", "192.0.2.2", "") + `]`,
			skipped: []string{where + "192.0.2.0/24 path without peer_id"},
			values:  []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "as-path"), `"64497"`}}},
		{name: "two paths of one peer",
			table: `[` + path("192.0.2.0/24", "192.0.2.1", `,"metric":1`) + `,` + path("192.0.2.0/24", "192.0.2.1", `,"metric":2`) + `]`,
			values: []leafWant{
				{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.1", "metric"), `1`},
				{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.1-2", "metric"), `2`},
			}},
		{name: "a value that does not fit",
			table:   `[` + path("192.0.2.0/24", "192.0.2.2", `,"metric":"far","weight":7`) + `]`,
			skipped: []string{where + "192.0.2.0/24 path 192.0.2.2 metric"},
			values:  []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "weight"), `7`}}},
		{name: "next hops that are no list",
			table:   `[` + path("192.0.2.0/24", "192.0.2.2", `,"nexthops":{"ip":"192.0.2.2"}`) + `]`,
			skipped: []string{where + "192.0.2.0/24 path 192.0.2.2 next-hop"},
			values:  []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "as-path"), `"64497"`}}},
		{name: "a next hop that is no object",
			table:   `[` + path("192.0.2.0/24", "192.0.2.2", `,"nexthops":[7,{"ip":"192.0.2.2"}]`) + `]`,
			skipped: []string{where + "192.0.2.0/24 path 192.0.2.2 next-hop 0"},
			values:  []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "next-hop=1", "ip"), `"192.0.2.2"`}}},
		{name: "a path that is no object",
			table:   `[7,` + path("192.0.2.0/24", "192.0.2.2", "") + `]`,
			skipped: []string{"ShowBgp(" + bgpInetArgs + ") entry 0"}},
		{name: "an empty AS path",
			table:  `[{"route_key":"192.0.2.0/24","peer_id":"192.0.2.2","path":"","weight":7}]`,
			values: []leafWant{{statePath(bgpTableSchema, inetEntry, "prefix=192.0.2.0/24", "path=192.0.2.2", "as-path"), ``}}},
		{name: "a table that is no list", table: `{}`, err: "ShowBgp(" + bgpInetArgs + ")"},
	} {
		summary := c.summary
		if summary == "" {
			summary = tableSummary(1, 0)
		}
		t.Run(c.name, func(t *testing.T) {
			area, q := bgpTable(Options{MaxBGPPrefixes: 10000}), bgpTableStub(summary, c.table, `[]`)
			if c.err != "" {
				if _, _, err := area.Read(context.Background(), q, nil); err == nil || !strings.Contains(err.Error(), c.err) {
					t.Errorf("err = %v", err)
				}
				return
			}
			checkValues(t, readArea(t, area, q, nil, c.skipped...), c.values)
		})
	}
}

func TestBGPTableFails(t *testing.T) {
	down := errors.New("router down")
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"summary", bgpTableStub(statetest.BGPTableSummary, statetest.BGPTableInet, statetest.BGPTableInet6).fail(bgpSummaryQuery, "", down)},
		{"table of inet", bgpTableStub(statetest.BGPTableSummary, statetest.BGPTableInet, statetest.BGPTableInet6).fail(bgpTableQuery, bgpInetArgs, down)},
		{"table of inet6", bgpTableStub(statetest.BGPTableSummary, statetest.BGPTableInet, statetest.BGPTableInet6).fail(bgpTableQuery, bgpInet6Args, down)},
	} {
		if _, _, err := bgpTable(Options{MaxBGPPrefixes: 10000}).Read(context.Background(), c.q, nil); !errors.Is(err, down) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestBGPTableOrder(t *testing.T) {
	path := func(prefix, peer string) string { return `{"route_key":"` + prefix + `","peer_id":"` + peer + `"}` }
	table := `[` + path("192.0.2.0/24", "192.0.2.2") + `,` + path("10.0.0.0/16", "192.0.2.2") + `,` +
		path("10.0.0.0/8", "(unspec)") + `,` + path("10.0.0.0/8", "192.0.2.10") + `,` + path("10.0.0.0/8", "192.0.2.9") + `]`
	tree := readArea(t, bgpTable(Options{MaxBGPPrefixes: 10000}), bgpTableStub(tableSummary(3, 0), table, `[]`), nil)
	text := plain(tree)
	for _, order := range [][]string{
		{`"prefix":"10.0.0.0/8"`, `"prefix":"10.0.0.0/16"`, `"prefix":"192.0.2.0/24"`},
		{`"peer":"192.0.2.9"`, `"peer":"192.0.2.10"`, `"peer":"(unspec)"`},
	} {
		at := -1
		for _, s := range order {
			i := strings.Index(text, s)
			if i <= at {
				t.Errorf("%s out of order: %s", s, text)
			}
			at = i
		}
	}
}
