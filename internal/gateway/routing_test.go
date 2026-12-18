package gateway

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

// The made-up answers of the routing queries that fit the models.
const (
	routeStatic    = statetest.RouteStatic
	routeBGP       = statetest.RouteBGP
	routeConnected = statetest.RouteConnected
	routeStatic2   = statetest.RouteStatic2
	routeSummary   = statetest.RouteSummary
	bgpNeighbors   = `[` + statetest.BGPDown + `,` + statetest.BGPUp + `]`

	inetRoutes  = "/routes-oper/family[name=inet]"
	staticRoute = inetRoutes + "/route[prefix=198.51.100.0/24]/entry[protocol=static]"
	// notifyWithin bounds the wait for the notification of a change on the
	// router; it spans a poll of the slowest area but LLDP.
	notifyWithin = 5 * time.Second
)

// The queries of the routes and of BGP that the tests count.
const (
	routeQuery        = "ShowRoute"
	summaryRouteQuery = "ShowSummaryRoute"
	summaryBGPQuery   = "ShowSummaryBgp"
	inetArgs          = "family: inet"
)

// The arguments of ShowBgp for the two families of the BGP table.
const (
	bgpInetArgs  = "family: inet, family_modifier: unicast"
	bgpInet6Args = "family: inet6, family_modifier: unicast"
)

// bothSummary is the summary both BGP areas read: the IPv4 family of the
// BGP area and the IPv6 family of the BGP table.
const bothSummary = `{"ipv4_unicast":` + statetest.BGPSummaryInet + `,"ipv6_unicast":` + statetest.BGPTableSummaryInet6 + `}`

// routingRouter is a fake router that answers the queries of every area,
// those of routes and BGP with the made-up answers.
func routingRouter(t *testing.T) *vyosfake.Router {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	router.SetQuery(summaryRouteQuery, inetArgs, routeSummary)
	router.SetQuery(routeQuery, inetArgs, `[`+routeStatic+`,`+routeBGP+`,`+routeConnected+`,`+routeStatic2+`]`)
	router.SetQuery(summaryBGPQuery, "", bothSummary)
	router.SetQuery("ShowNeighborsBgp", "", bgpNeighbors)
	router.SetQuery("ShowBgp", bgpInetArgs, statetest.BGPTableInet)
	router.SetQuery("ShowBgp", bgpInet6Args, statetest.BGPTableInet6)
	return router
}

func TestRoutingState(t *testing.T) {
	router := routingRouter(t)
	g := startGateway(t, router)
	caps, err := g.client.Capabilities(t.Context(), &gpb.CapabilityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var models []string
	for _, m := range caps.SupportedModels {
		models = append(models, m.Name)
	}
	if got := strings.Join(models, " "); !strings.Contains(got, " vyos-routes-oper vyos-bgp-oper") {
		t.Errorf("models: %s", got)
	}
	for path, want := range map[string]string{
		staticRoute + "/selected":                               `true`,
		staticRoute + "/next-hop[index=0]/ip":                   `"192.0.2.1"`,
		inetRoutes + "/summary[type=static]/rib":                `2`,
		"/bgp-oper/neighbor[address=2001:db8::2]/bgp-state":     `"Active"`,
		"/bgp-oper/neighbor[address=192.0.2.2]/remote-as":       `64497`,
		"/bgp-oper/family[name=ipv4_unicast]/failed-peers":      `1`,
		"/routes-oper/family[name=inet6]/name":                  `"inet6"`,
		inetRoutes + "/route[prefix=192.0.2.0/24]/prefix":       `"192.0.2.0/24"`,
		"/bgp-oper/neighbor[address=2001:db8::2]/neighbor-addr": `"2001:db8::2"`,
	} {
		if got := g.await(path, gpb.GetRequest_STATE, 5*time.Second); got != want {
			t.Errorf("%s = %s, want %s", path, got, want)
		}
	}
	if err := g.set(inetRoutes+"/routes-total", "7"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("Set of state: %v", err)
	}

	// A route goes away while the router lists the others in another order.
	notes := gnmitest.Watch(t, g.client, inetRoutes+"/route")
	router.SetQuery(routeQuery, inetArgs, `[`+routeStatic+`,`+routeStatic2+`,`+routeBGP+`]`)
	select {
	case got := <-notes:
		if want := []string{"delete " + inetRoutes + "/route[prefix=192.0.2.0/24]"}; !slices.Equal(got, want) {
			t.Errorf("notification %q, want %q", got, want)
		}
	case <-time.After(notifyWithin):
		t.Fatalf("no notification\n%s", g.log.String())
	}
	// One more poll of the routes, complete, brings nothing further.
	router.AwaitAsked(routeQuery, inetArgs, router.Asked(routeQuery, inetArgs)+2)
	select {
	case got := <-notes:
		t.Errorf("a further notification: %q", got)
	default:
	}
	if log := g.log.String(); strings.Contains(log, "level=WARN msg=\"cannot read the state\"") || strings.Contains(log, "do not fit the model") {
		t.Errorf("log:\n%s", log)
	}
}

func TestRoutingStateOverCap(t *testing.T) {
	router := routingRouter(t)
	var mu sync.Mutex
	var asked []string
	router.OnQuery = func(name, args string) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, name+"("+args+")")
	}
	g := startGateway(t, router, "state-max-routes", "3")
	if got := g.await(inetRoutes+"/table-omitted", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Errorf("table-omitted = %s", got)
	}
	if got := g.get(inetRoutes+"/routes-total", gpb.GetRequest_STATE); got != `4` {
		t.Errorf("routes-total = %s", got)
	}
	if got := g.get(staticRoute+"/selected", gpb.GetRequest_STATE); got != "NotFound" {
		t.Errorf("a route of the omitted table: %s", got)
	}
	// One more poll of the routes, complete.
	router.AwaitAsked(summaryRouteQuery, inetArgs, router.Asked(summaryRouteQuery, inetArgs)+2)
	if n := strings.Count(g.log.String(), "is not read"); n != 1 {
		t.Errorf("%d records of the omitted table:\n%s", n, g.log.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(asked, "ShowRoute(family: inet)") || !slices.Contains(asked, "ShowSummaryRoute(family: inet)") {
		t.Errorf("queries: %q", asked)
	}
}

func TestRoutingStateNoBGP(t *testing.T) {
	router := routingRouter(t)
	router.SetQuery(summaryBGPQuery, "", `{}`)
	var mu sync.Mutex
	neighbours, tables := 0, 0
	router.OnQuery = func(name, _ string) {
		mu.Lock()
		defer mu.Unlock()
		if name == "ShowNeighborsBgp" {
			neighbours++
		}
		if name == "ShowBgp" {
			tables++
		}
	}
	g := startGateway(t, router)
	if got := g.await("/bgp-oper", gpb.GetRequest_STATE, 5*time.Second); got != `{}` {
		t.Errorf("/bgp-oper = %s", got)
	}
	if got := g.await("/bgp-table-oper", gpb.GetRequest_STATE, 5*time.Second); got != `{}` {
		t.Errorf("/bgp-table-oper = %s", got)
	}
	if got := g.await(staticRoute+"/selected", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Errorf("selected = %s", got)
	}
	// More polls of both BGP areas, which both ask the summary: three of
	// bgp at its pace.
	router.AwaitAsked(summaryBGPQuery, "", router.Asked(summaryBGPQuery, "")+4)
	for _, area := range []string{"bgp", "bgp-table"} {
		if n := strings.Count(g.log.String(), "msg=\""+area+" is not configured on the router"); n != 1 {
			t.Errorf("%d records of %s not configured:\n%s", n, area, g.log.String())
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if neighbours != 0 || tables != 0 {
		t.Errorf("the neighbours were asked for %d times, the tables %d times", neighbours, tables)
	}
}

const (
	bgpTables = "/bgp-table-oper/family[name=ipv4_unicast]"
	bgpPath   = bgpTables + "/prefix[prefix=203.0.113.0/24]/path[peer=192.0.2.2]"
	bgpGone   = bgpTables + "/prefix[prefix=192.0.2.128/25]"
)

func TestBGPTableState(t *testing.T) {
	router := routingRouter(t)
	g := startGateway(t, router, "state-max-bgp-prefixes", "10")
	for path, want := range map[string]string{
		bgpPath + "/bestpath":                                      `true`,
		bgpPath + "/as-path":                                       `"64497"`,
		bgpTables + "/prefixes-total":                              `3`,
		"/bgp-table-oper/family[name=ipv6_unicast]/prefixes-total": `1`,
	} {
		if got := g.await(path, gpb.GetRequest_STATE, 5*time.Second); got != want {
			t.Errorf("%s = %s, want %s", path, got, want)
		}
	}

	// A prefix goes away from the router's table.
	notes := gnmitest.Watch(t, g.client, bgpTables+"/prefix")
	kept, _, _ := strings.Cut(statetest.BGPTableInet, `,{"path_from":"external","prefix":"192.0.2.128"`)
	router.SetQuery("ShowBgp", bgpInetArgs, kept+"]")
	select {
	case got := <-notes:
		if want := []string{"delete " + bgpGone}; !slices.Equal(got, want) {
			t.Errorf("notification %q, want %q", got, want)
		}
	case <-time.After(notifyWithin):
		t.Fatalf("no notification\n%s", g.log.String())
	}
}

func TestBGPTableStateOverCap(t *testing.T) {
	router := routingRouter(t)
	var mu sync.Mutex
	var asked []string
	router.OnQuery = func(name, args string) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, name+"("+args+")")
	}
	g := startGateway(t, router, "state-max-bgp-prefixes", "1")
	if got := g.await(bgpTables+"/table-omitted", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Errorf("table-omitted = %s", got)
	}
	if got := g.get(bgpTables+"/prefixes-total", gpb.GetRequest_STATE); got != `3` {
		t.Errorf("prefixes-total = %s", got)
	}
	if got := g.get(bgpPath+"/bestpath", gpb.GetRequest_STATE); got != "NotFound" {
		t.Errorf("a path of the omitted table: %s", got)
	}
	// The table of the family within the cap is served.
	if got := g.await("/bgp-table-oper/family[name=ipv6_unicast]/prefix[prefix=2001:db8:100::/48]/path[peer=2001:db8::2]/bestpath", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Errorf("bestpath of inet6 = %s", got)
	}
	if got := g.await(staticRoute+"/selected", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Errorf("selected = %s", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if slices.Contains(asked, "ShowBgp("+bgpInetArgs+")") || !slices.Contains(asked, "ShowBgp("+bgpInet6Args+")") {
		t.Errorf("queries: %q", asked)
	}
}

// A family whose count crosses the cap between two polls.
func TestBGPTableStateCrossesCap(t *testing.T) {
	router := routingRouter(t)
	var mu sync.Mutex
	var asked []string
	inet6 := make(chan struct{}, 1)
	router.OnQuery = func(name, args string) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, name+"("+args+")")
		if name == "ShowBgp" && args == bgpInet6Args {
			select {
			case inet6 <- struct{}{}:
			default:
			}
		}
	}
	g := startGateway(t, router, "state-max-bgp-prefixes", "10")
	if got := g.await(bgpPath+"/bestpath", gpb.GetRequest_STATE, 5*time.Second); got != `true` {
		t.Fatalf("bestpath = %s", got)
	}
	notes := gnmitest.Watch(t, g.client, bgpTables)
	prefixes := []string{"192.0.2.128/25", "198.51.100.0/24", "203.0.113.0/24"}
	entry := func(prefix string) string { return bgpTables + "/prefix[prefix=" + prefix + "]" }

	// The family rises over the cap: its prefixes go, table-omitted comes.
	router.SetQuery(summaryBGPQuery, "", summaryWithInet(t, 11))
	omitted := bgpTables + "/table-omitted true"
	got := awaitLines(t, g, notes, func(got []string) bool {
		return slices.Contains(got, omitted) && !slices.ContainsFunc(prefixes, func(p string) bool { return !deleted(got, entry(p)) })
	})
	for _, line := range got {
		if line != omitted && line != bgpTables+"/prefixes-total 11" && !slices.ContainsFunc(prefixes, func(p string) bool { return deleted([]string{line}, entry(p)) }) {
			t.Errorf("notification %q", line)
		}
	}

	// A poll of the family over the cap asks no table.
	mu.Lock()
	since := len(asked)
	mu.Unlock()
	deadline := time.After(notifyWithin)
	for polled := false; !polled; {
		select {
		case <-inet6:
		case <-deadline:
			t.Fatalf("no poll of the BGP table\n%s", g.log.String())
		}
		mu.Lock()
		later := slices.Clone(asked[since:])
		mu.Unlock()
		polled = slices.Contains(later, "ShowBgp("+bgpInet6Args+")")
		if slices.Contains(later, "ShowBgp("+bgpInetArgs+")") {
			t.Errorf("the table over the cap was asked: %q", later)
		}
	}

	// Back within the cap: table-omitted goes, the prefixes come again.
	router.SetQuery(summaryBGPQuery, "", bothSummary)
	back := []string{"delete " + bgpTables + "/table-omitted", bgpTables + "/prefixes-total 3", bgpPath + "/bestpath true"}
	for _, p := range prefixes {
		back = append(back, entry(p)+"/prefix "+strconv.Quote(p))
	}
	awaitLines(t, g, notes, func(got []string) bool {
		return !slices.ContainsFunc(back, func(w string) bool { return !slices.Contains(got, w) })
	})
}

// summaryWithInet is bothSummary with rib_count prefixes in its IPv4 family.
func summaryWithInet(t *testing.T, prefixes int) string {
	t.Helper()
	var summary map[string]map[string]any
	if err := json.Unmarshal([]byte(bothSummary), &summary); err != nil {
		t.Fatal(err)
	}
	summary["ipv4_unicast"]["rib_count"] = prefixes
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// awaitLines collects the lines of notifications until done says they
// are complete, and returns them.
func awaitLines(t *testing.T, g *gateway, notes <-chan []string, done func(got []string) bool) []string {
	t.Helper()
	var got []string
	deadline := time.After(notifyWithin)
	for !done(got) {
		select {
		case lines := <-notes:
			got = append(got, lines...)
		case <-deadline:
			t.Fatalf("notifications %q\n%s", got, g.log.String())
		}
	}
	return got
}

// deleted reports whether one of the lines deletes the path or a path
// above it.
func deleted(lines []string, path string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		d, ok := strings.CutPrefix(line, "delete ")
		return ok && (path == d || strings.HasPrefix(path, d+"/") || strings.HasPrefix(path, d+"["))
	})
}

// The caps of the routes and of the BGP table are independent.
func TestStateCapsIndependent(t *testing.T) {
	for _, c := range []struct {
		shared      []any
		served      string
		wantServed  string
		omitted     string
		wantOmitted string
	}{
		{[]any{"state-max-routes", "0"}, bgpPath + "/bestpath", `true`, inetRoutes + "/table-omitted", `true`},
		{[]any{"state-max-bgp-prefixes", "0"}, staticRoute + "/selected", `true`, bgpTables + "/table-omitted", `true`},
	} {
		g := startGateway(t, routingRouter(t), c.shared...)
		if got := g.await(c.served, gpb.GetRequest_STATE, 5*time.Second); got != c.wantServed {
			t.Errorf("%v: %s = %s", c.shared, c.served, got)
		}
		if got := g.await(c.omitted, gpb.GetRequest_STATE, 5*time.Second); got != c.wantOmitted {
			t.Errorf("%v: %s = %s", c.shared, c.omitted, got)
		}
	}
}
