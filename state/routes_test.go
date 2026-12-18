package state

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
)

const (
	routeQuery        = "ShowRoute"
	routeSummaryQuery = "ShowSummaryRoute"
	inetArgs          = "family: inet"
	inet6Args         = "family: inet6"

	routeNote = "the routing table of family inet has more routes than the limit and is not read"
)

// The made-up table of family inet and its summary.
const (
	routeStatic    = statetest.RouteStatic
	routeBGP       = statetest.RouteBGP
	routeConnected = statetest.RouteConnected
	routeStatic2   = statetest.RouteStatic2
	routeNoPrefix  = statetest.RouteNoPrefix
	routeSummary   = statetest.RouteSummary

	// routeNoPrefixSkipped is what routeTable has skipped.
	routeNoPrefixSkipped = "family inet route without prefix"

	routeTable = `[` + routeStatic + `,` + routeBGP + `,` + routeConnected + `,` + routeStatic2 + `,` + routeNoPrefix + `]`
)

// routeStub answers the four queries: the summary and table given for
// inet, an empty summary for inet6.
func routeStub(summary, table string) *stubQuerier {
	return (&stubQuerier{}).
		set(routeSummaryQuery, inetArgs, summary).set(routeQuery, inetArgs, table).
		set(routeSummaryQuery, inet6Args, `{}`).set(routeQuery, inet6Args, `[]`)
}

func TestRoutesLab(t *testing.T) {
	q := (&stubQuerier{}).
		set(routeSummaryQuery, inetArgs, recorded(t, "route-summary-inet.json", routeSummaryQuery)).
		set(routeQuery, inetArgs, recorded(t, "route-inet.json", routeQuery)).
		set(routeSummaryQuery, inet6Args, recorded(t, "route-summary-inet6.json", routeSummaryQuery)).
		set(routeQuery, inet6Args, recorded(t, "route-inet6.json", routeQuery))
	tree := readArea(t, routes(Options{MaxRoutes: 20000}), q, nil)
	golden(t, tree, "routes.gnmi.json")
	for _, c := range []struct {
		path []data.Elem
		want string
	}{
		{statePath(routesSchema, "family=inet", "route=10.99.102.0/24", "entry=bgp", "selected"), `true`},
		{statePath(routesSchema, "family=inet", "route=10.99.102.0/24", "entry=static", "distance"), `250`},
		{statePath(routesSchema, "family=inet", "route=10.99.102.0/24", "entry=static", "selected"), ``},
		{statePath(routesSchema, "family=inet", "route=10.99.202.0/24", "entry=static", "next-hop=0", "blackhole"), `true`},
		{statePath(routesSchema, "family=inet", "route=10.99.203.0/24", "entry=static", "next-hop=1", "ip"), `"10.99.0.4"`},
		{statePath(routesSchema, "family=inet", "route=10.99.204.0/24", "entry=static", "next-hop=0", "recursive"), `true`},
		{statePath(routesSchema, "family=inet", "route=10.99.204.0/24", "entry=static", "next-hop=1", "resolver"), `true`},
		{statePath(routesSchema, "family=inet6", "route=fd00:99:102::/64", "entry=bgp", "selected"), `true`},
		{statePath(routesSchema, "family=inet6", "route=fe80::/64", "entry=connected-4", "selected"), `true`},
	} {
		if got := value(t, tree, c.path...); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
}

func TestRoutesShape(t *testing.T) {
	q := routeStub(routeSummary, routeTable)
	tree := readArea(t, routes(Options{MaxRoutes: 20000}), q, nil, routeNoPrefixSkipped)
	route := "route=198.51.100.0/24"
	for _, c := range []struct {
		path []data.Elem
		want string
	}{
		{statePath(routesSchema, "family=inet", "routes-total"), `4`},
		{statePath(routesSchema, "family=inet", "routes-total-fib"), `2`},
		{statePath(routesSchema, "family=inet", "summary=static", "fib"), `1`},
		{statePath(routesSchema, "family=inet", route, "entry=static", "selected"), `true`},
		{statePath(routesSchema, "family=inet", route, "entry=static", "next-hop=1", "ip"), `"192.0.2.2"`},
		{statePath(routesSchema, "family=inet", route, "entry=bgp", "selected"), ``},
		{statePath(routesSchema, "family=inet", route, "entry=bgp", "metric"), `5`},
		{statePath(routesSchema, "family=inet", route, "entry=static-2", "table"), `7`},
		{statePath(routesSchema, "family=inet", "route=192.0.2.0/24", "entry=connected", "next-hop=0", "ip"), ``},
		{statePath(routesSchema, "family=inet", "route=192.0.2.0/24", "entry=connected", "next-hop=0", "directly-connected"), `true`},
		{statePath(routesSchema, "family=inet", "table-omitted"), ``},
		{statePath(routesSchema, "family=inet6", "routes-total"), ``},
		{statePath(routesSchema, "family=inet6", "name"), `"inet6"`},
	} {
		if got := value(t, tree, c.path...); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
	text := plain(tree)
	for _, left := range []string{"uptime", "internal", "interface-index", "flags", "prefix-len"} {
		if strings.Contains(text, left) {
			t.Errorf("%s is served: %s", left, text)
		}
	}
	// The prefixes are in the order of their addresses.
	if a, b := strings.Index(text, `"192.0.2.0/24"`), strings.Index(text, `"198.51.100.0/24"`); a < 0 || a > b {
		t.Errorf("order of the prefixes: %s", text)
	}
	if slices.Contains(q.calls, call(routeQuery, inet6Args)) {
		t.Errorf("the table of an empty family is asked for: %q", q.calls)
	}
}

func TestRoutesOrder(t *testing.T) {
	want := readArea(t, routes(Options{MaxRoutes: 20000}), routeStub(routeSummary, routeTable), nil, routeNoPrefixSkipped)
	// Reversed; the two static candidates of one prefix keep their order,
	// which is what numbers them.
	table := `[` + routeNoPrefix + `,` + routeStatic + `,` + routeConnected + `,` + routeBGP + `,` + routeStatic2 + `]`
	summary := `{"routes_total_fib":2,"routes_total":4,"routes":[{"type":"connected","rib":1,"fib":1,"fib_off_loaded":0,"fib_trapped":0},{"type":"static","rib":2,"fib":1,"fib_off_loaded":0,"fib_trapped":0}]}`
	got := readArea(t, routes(Options{MaxRoutes: 20000}), routeStub(summary, table), nil, routeNoPrefixSkipped)
	if plain(got) != plain(want) {
		t.Errorf("got  %s\nwant %s", plain(got), plain(want))
	}
}

func TestRoutesCap(t *testing.T) {
	for _, c := range []struct {
		name    string
		limit   int
		summary string
		omitted bool
		notes   []string
		skipped []string
	}{
		{"over the limit", 3, routeSummary, true, []string{routeNote}, nil},
		// No table is read by choice: nothing to note.
		{"no table at all", 0, routeSummary, true, nil, nil},
		{"no table at all, none to read", 0, `{"routes":[],"routes_total":0,"routes_total_fib":0}`, true, nil, nil},
		{"at the limit", 4, routeSummary, false, nil, []string{routeNoPrefixSkipped}},
	} {
		q := routeStub(c.summary, routeTable)
		tree := readArea(t, routes(Options{MaxRoutes: c.limit}), q, nil, c.skipped...)
		text := plain(tree)
		if notes := routes(Options{MaxRoutes: c.limit}).Notes(tree); !reflect.DeepEqual(notes, c.notes) {
			t.Errorf("%s: notes %q", c.name, notes)
		}
		// A family without routes is one whose table is not read at limit 0.
		if got, want := value(t, tree, statePath(routesSchema, "family=inet6", "table-omitted")...), map[bool]string{true: `true`}[c.limit == 0]; got != want {
			t.Errorf("%s: table-omitted of inet6 = %q", c.name, got)
		}
		asked := slices.Contains(q.calls, call(routeQuery, inetArgs))
		if !c.omitted {
			if !asked || value(t, tree, statePath(routesSchema, "family=inet", "table-omitted")...) != "" || !strings.Contains(text, `"route"`) {
				t.Errorf("%s: asked %v, tree %s", c.name, asked, text)
			}
			continue
		}
		if asked {
			t.Errorf("%s: the table is asked for: %q", c.name, q.calls)
		}
		if got := value(t, tree, statePath(routesSchema, "family=inet", "table-omitted")...); got != `true` {
			t.Errorf("%s: table-omitted = %s", c.name, got)
		}
		if strings.Contains(text, `"route"`) {
			t.Errorf("%s: routes are served: %s", c.name, text)
		}
		if c.summary != routeSummary {
			continue
		}
		if got := value(t, tree, statePath(routesSchema, "family=inet", "routes-total")...); got != `4` {
			t.Errorf("%s: routes-total = %s", c.name, got)
		}
		if got := value(t, tree, statePath(routesSchema, "family=inet", "summary=static", "rib")...); got != `2` {
			t.Errorf("%s: rib of static = %s", c.name, got)
		}
	}
}

func TestRoutesBadAnswers(t *testing.T) {
	down := errors.New("router down")
	for _, c := range []struct {
		name string
		q    *stubQuerier
		want string // part of the error
		is   error
	}{
		{"summary is a list", routeStub(`[]`, routeTable), "ShowSummaryRoute(family: inet)", nil},
		{"summary is null", routeStub(`null`, routeTable), "ShowSummaryRoute(family: inet)", nil},
		{"summary without total", routeStub(`{"routes":[]}`, routeTable), "ShowSummaryRoute(family: inet)", nil},
		{"total is text", routeStub(`{"routes":[],"routes_total":"many"}`, routeTable), "ShowSummaryRoute(family: inet)", nil},
		{"table is an object", routeStub(routeSummary, `{}`), "ShowRoute(family: inet)", nil},
		{"summary fails", routeStub(routeSummary, routeTable).fail(routeSummaryQuery, inetArgs, down), "family: inet", down},
		{"table fails", routeStub(routeSummary, routeTable).fail(routeQuery, inetArgs, down), "family: inet", down},
	} {
		_, _, err := routes(Options{MaxRoutes: 20000}).Read(context.Background(), c.q, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) || c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestRoutesOddMembers(t *testing.T) {
	table := `[7,{"prefix":"192.0.2.0/24","protocol":"static","distance":"far","nexthops":{"ip":"192.0.2.1"}},` +
		`{"prefix":"203.0.113.0/24"},{"protocol":"kernel"},{"protocol":"kernel"},` +
		`{"prefix":"192.0.2.0/24","protocol":"kernel","selected":null,"nexthops":[7,{"ip":"192.0.2.1","weight":-1}]}]`
	summary := `{"routes":[{"rib":1},{"type":"static","rib":1},{"type":"static","rib":2},"x"],"routes_total":2}`
	want := []string{
		"family inet summary without type",
		"family inet summary static (again)",
		"family inet summary entry 3",
		"ShowRoute(family: inet) entry 0",
		"family inet route 192.0.2.0/24 entry static distance",
		"family inet route 192.0.2.0/24 entry static next-hop",
		"family inet route 203.0.113.0/24 entry without protocol",
		"family inet route without prefix",
		"family inet route without prefix",
		"family inet route 192.0.2.0/24 entry kernel next-hop 0",
		"family inet route 192.0.2.0/24 entry kernel next-hop 1 weight",
	}
	tree := readArea(t, routes(Options{MaxRoutes: 20000}), routeStub(summary, table), nil, want...)
	if got := value(t, tree, statePath(routesSchema, "family=inet", "route=192.0.2.0/24", "entry=kernel", "next-hop=1", "ip")...); got != `"192.0.2.1"` {
		t.Errorf("ip of the next hop = %s", got)
	}
	// A summary whose routes are no list.
	readArea(t, routes(Options{MaxRoutes: 20000}), routeStub(`{"routes":7,"routes_total":0}`, `[]`), nil, "family inet summary")
	readArea(t, routes(Options{MaxRoutes: 20000}), routeStub(`{"routes":null,"routes_total":0}`, `[]`), nil)
}

func TestComparePrefixes(t *testing.T) {
	want := []string{"10.0.0.0/8", "10.0.0.0/16", "192.0.2.0/24", "2001:db8::/32", "default", "x"}
	got := []string{"x", "2001:db8::/32", "192.0.2.0/24", "default", "10.0.0.0/16", "10.0.0.0/8"}
	slices.SortFunc(got, comparePrefixes)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sorted %q", got)
	}
}

// generatedRoutes is a summary and a table of n routes of the made-up
// shape, one next hop each, the metric as given.
func generatedRoutes(n, metric int) (summary, table string) {
	var b strings.Builder
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"prefix":"10.%d.%d.%d/32","prefix_len":32,"protocol":"static","selected":true,"dest_selected":true,"installed":true,"distance":1,"metric":%d,"table":254,"vrf_name":"default","uptime":"00:01:02","internal_flags":8,"nexthops":[{"ip":"192.0.2.1","afi":"ipv4","interface_name":"eth0","interface_index":2,"active":true,"fib":true,"weight":1,"flags":3}]}`,
			i>>16, i>>8&255, i&255, metric)
	}
	b.WriteByte(']')
	return fmt.Sprintf(`{"routes":[{"type":"static","rib":%d,"fib":%d,"fib_off_loaded":0,"fib_trapped":0}],"routes_total":%d,"routes_total_fib":%d}`, n, n, n, n), b.String()
}

func BenchmarkRoutes10000(b *testing.B) { benchmarkRoutes(b, 10000) }

func BenchmarkRoutes20000(b *testing.B) { benchmarkRoutes(b, 20000) }

// One poll of a table of n routes: the read, and the difference to the
// tree before, in which every route has changed.
func benchmarkRoutes(b *testing.B, n int) {
	area := routes(Options{MaxRoutes: n})
	before := readArea(b, area, routeStub(generatedRoutes(n, 0)), nil)
	root, err := data.Resolve(before.Schema(), statePath(routesSchema))
	if err != nil {
		b.Fatal(err)
	}
	summary, table := generatedRoutes(n, 1)
	for b.Loop() {
		tree := readArea(b, area, routeStub(summary, table), before)
		if updates, _ := data.Leaves(before, tree, root); len(updates) != n {
			b.Fatalf("%d updates", len(updates))
		}
	}
}

// The table grows over the limit between two polls: its routes leave as
// one delete, and the counts stay.
func TestRoutesGrowOverCap(t *testing.T) {
	area := routes(Options{MaxRoutes: 4})
	before := readArea(t, area, routeStub(routeSummary, routeTable), nil, routeNoPrefixSkipped)
	grown := strings.Replace(routeSummary, `"routes_total":4`, `"routes_total":5`, 1)
	q := routeStub(grown, routeTable)
	after := readArea(t, area, q, before)
	if slices.Contains(q.calls, call(routeQuery, inetArgs)) {
		t.Errorf("the table is asked for: %q", q.calls)
	}
	root, err := data.Resolve(before.Schema(), statePath(routesSchema))
	if err != nil {
		t.Fatal(err)
	}
	updates, deletes := data.Leaves(before, after, root)
	var changed []string
	for _, u := range updates {
		changed = append(changed, u.Node.Schema().Name+"="+string(data.JSON(u.Node, false)))
	}
	if want := []string{"routes-total=5", "table-omitted=true"}; !reflect.DeepEqual(changed, want) {
		t.Errorf("updates %q, want %q", changed, want)
	}
	// The one delete is that of the family's routes: nothing else is gone.
	if len(deletes) != 1 {
		t.Errorf("%d deletes, want the one of the family's routes", len(deletes))
	}
	if got := value(t, after, statePath(routesSchema, "family=inet", "summary=static", "rib")...); got != `2` {
		t.Errorf("rib of static = %s", got)
	}
	if got := value(t, after, statePath(routesSchema, "family=inet", "route=192.0.2.0/24")...); got != "" {
		t.Errorf("a route is served: %s", got)
	}
	if notes := area.Notes(after); !reflect.DeepEqual(notes, []string{routeNote}) || len(area.Notes(before)) != 0 {
		t.Errorf("notes %q", notes)
	}
}
