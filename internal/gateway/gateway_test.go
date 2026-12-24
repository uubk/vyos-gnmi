package gateway

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/internal/targettest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

func TestServes(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1","config-management":{"commit-confirm":{"action":"reload"}}}}`)
	tlsDir, creds := targettest.NewTLS(t)
	args := withRouter(t, router, targettest.Shared("reread", "50ms"), []string{"-tls", tlsDir, "-listen", "127.0.0.1:0"})
	ctx := t.Context()
	g := gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		return Run(ctx, args, log, func(a, _ net.Addr) { ready(a) })
	}, append(targettest.Target(testTarget), grpc.WithTransportCredentials(creds))...)
	c := g.Client

	caps, err := c.Capabilities(ctx, &gpb.CapabilityRequest{})
	if err != nil || caps.SupportedModels[0].Name != "vyos" {
		t.Fatalf("Capabilities: %v %v", caps, err)
	}
	for _, enc := range []gpb.Encoding{gpb.Encoding_JSON, gpb.Encoding_JSON_IETF, gpb.Encoding_PROTO} {
		if !slices.Contains(caps.SupportedEncodings, enc) {
			t.Errorf("missing %s in %v", enc, caps.SupportedEncodings)
		}
	}
	host := gnmitest.Path("/vyos/system/host-name")
	var got string
	testkit.Eventually(t, "the host-name", func() bool {
		resp, err := c.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{host}})
		if err != nil {
			return false
		}
		got = gnmitest.Value(resp.Notification[0].Update[0].Val)
		return true
	})
	if got != `"r1"` {
		t.Errorf("host-name = %s", got)
	}
	_, err = c.Set(ctx, &gpb.SetRequest{Update: []*gpb.Update{{
		Path: gnmitest.Path("/vyos/interfaces/dummy[name=dum0]/description"),
		Val:  &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "x"}},
	}}})
	if err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !strings.Contains(router.Config(), `"dum0":{"description":"x"}`) || router.Pending() || router.ConfirmMinutes() != 2 || router.Saved() != 1 {
		t.Errorf("router: %s, pending %v, minutes %d, saved %d", router.Config(), router.Pending(), router.ConfirmMinutes(), router.Saved())
	}

	stream, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if err := g.Stop(t); err != nil {
		t.Errorf("Run: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("Run took %v to stop with a stream open", took)
	}
	log := g.Log.String()
	if strings.Contains(log, router.Key) {
		t.Errorf("the key is in the log:\n%s", log)
	}
	if !strings.Contains(log, "serving gNMI") || !strings.Contains(log, "router="+router.URL) {
		t.Errorf("log:\n%s", log)
	}
}

// summaryInterfacesQuery is the query of the interfaces that the tests count.
const summaryInterfacesQuery = "ShowSummaryInterfaces"

// wireguardArgs asks the interface summary for the WireGuard interfaces.
const wireguardArgs = `intf_type: "wireguard"`

const routerConfig = `{"system":{"host-name":"r1","config-management":{"commit-confirm":{"action":"reload"}}}}`

// setState makes the fake router answer the queries of every state area.
func setState(router *vyosfake.Router) {
	router.SetQuery(summaryInterfacesQuery, "", `[{"ifname":"eth0","oper_state":"up","admin_state":"up","addr":["192.0.2.1/24"],"mtu":1500}]`)
	router.SetQuery("ShowCountersInterfaces", "", `[{"ifname":"eth0","rx_bytes":18446744073709551615}]`)
	router.SetQuery("ShowKernelInterfaces", "", `[{"ifname":"eth0","ifindex":3}]`)
	router.SetQuery("ShowNeighborsLldp", "", `{"lldp":{"interface":{"eth0":{"via":"LLDP","chassis":{"sw1":{"id":{"type":"mac","value":"00:00:5e:00:53:01"}}}}}}}`)
	for _, family := range []string{"inet", "inet6"} {
		for _, state := range []string{"reachable", "stale", "failed", "permanent"} {
			router.SetQuery("ShowNeighbor", "family: "+family+", state: "+state, `[]`)
		}
	}
	for _, family := range []string{"inet", "inet6"} {
		router.SetQuery(summaryRouteQuery, "family: "+family, `{}`)
	}
	router.SetQuery(summaryBGPQuery, "", `{}`)
	router.SetQuery("ShowVersion", "", statetest.SystemVersion)
	router.SetQuery("ShowUptime", "", statetest.SystemUptime)
	router.SetQuery("ShowSummaryCpu", "", statetest.SystemCPU)
	router.SetQuery("ShowMemory", "", statetest.SystemMemory)
	router.SetQuery("ShowStorage", "", statetest.SystemStorage)
	router.SetQuery(connectionsIPsecQuery, "", statetest.IPsecConnections)
	router.SetQuery("ShowSaIpsec", "", statetest.IPsecSAs)
	router.SetQuery(poolsDHCPQuery, inetArgs, statetest.DHCPPools)
	router.SetQuery("ShowServerLeasesDhcp", "family: inet, state: all, origin: local", statetest.DHCPLeases)
	router.SetQuery("ShowServerStaticMappingsDhcp", "family: inet", statetest.DHCPStatic)
	router.SetQuery(poolsDHCPQuery, "family: inet6", statetest.DHCPPools6)
	router.SetQuery("ShowServerLeasesDhcp", "family: inet6, state: all, origin: local", statetest.DHCPLeases6)
	router.SetQuery("ShowServerStaticMappingsDhcp", "family: inet6", statetest.DHCPStatic6)
	router.SetQuery("ShowNeighbor", "family: inet, state: reachable", `[{"dst":"192.0.2.2","dev":"eth0","lladdr":"00:00:5e:00:53:02","state":["REACHABLE"]}]`)
	router.SetQuery(summaryInterfacesQuery, wireguardArgs, statetest.WireGuardInterfaces)
	router.SetShow("interfaces wireguard wg0 summary", statetest.WireGuardSummary)
}

// gateway is a gateway that runs against a fake router until the test ends.
type gateway struct {
	t      *testing.T
	client gpb.GNMIClient
	// own reaches the gateway's own model: its calls name no router.
	own gpb.GNMIClient
	log *testkit.Buffer
}

// startGateway runs the gateway with a state poll of a second and the
// members of shared, each a name and the JSON value the targets file states
// for it in the defaults, and waits until it serves the configuration.
func startGateway(t *testing.T, router *vyosfake.Router, shared ...any) *gateway {
	t.Helper()
	tlsDir, creds := targettest.NewTLS(t)
	args := withRouter(t, router, targettest.Shared(append([]any{"state-poll", "1s"}, shared...)...), []string{"-tls", tlsDir, "-listen", "127.0.0.1:0"})
	r := gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		return Run(ctx, args, log, func(a, _ net.Addr) { ready(a) })
	}, append(targettest.Target(testTarget), grpc.WithTransportCredentials(creds))...)
	// The connection of Client names the router in every call; one without
	// it reaches the gateway's own model.
	conn, err := grpc.NewClient(r.Conn.Target(), grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	g := &gateway{t: t, client: r.Client, own: gpb.NewGNMIClient(conn), log: r.Log}
	g.await("/vyos/system/host-name", gpb.GetRequest_ALL, 5*time.Second)
	return g
}

// get returns the value at the path, or the status code of the error.
func (g *gateway) get(path string, typ gpb.GetRequest_DataType) string {
	g.t.Helper()
	req := &gpb.GetRequest{Type: typ}
	if path != "/" {
		req.Path = []*gpb.Path{gnmitest.Path(path)}
	}
	resp, err := g.client.Get(g.t.Context(), req)
	if err != nil {
		return status.Code(err).String()
	}
	if len(resp.Notification[0].Update) == 0 {
		return ""
	}
	return gnmitest.Value(resp.Notification[0].Update[0].Val)
}

// await waits until the path is served and returns its value.
func (g *gateway) await(path string, typ gpb.GetRequest_DataType, within time.Duration) string {
	g.t.Helper()
	deadline := time.Now().Add(within)
	for {
		got := g.get(path, typ)
		if got != codes.Unavailable.String() && got != codes.NotFound.String() {
			return got
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("%s: %s after %v\n%s", path, got, within, g.log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// setOwn changes the string value at the path of the gateway's own model.
func (g *gateway) setOwn(path, value string) error {
	g.t.Helper()
	_, err := g.own.Set(g.t.Context(), &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(path),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: value}},
	}}})
	return err
}

func (g *gateway) set(path, value string) error {
	g.t.Helper()
	_, err := g.client.Set(g.t.Context(), &gpb.SetRequest{Update: []*gpb.Update{{
		Path: gnmitest.Path(path),
		Val:  &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: value}},
	}}})
	return err
}

// serveState runs a gateway against a router with state, reads the state of
// every area and makes one change.
func serveState(t *testing.T) (*gateway, *vyosfake.Router) {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	g := startGateway(t, router)
	for path, want := range map[string]string{
		"/interfaces-oper/interface[name=eth0]/oper-state":                       `"up"`,
		"/interfaces-oper/interface[name=eth0]/counters/rx-bytes":                `18446744073709551615`,
		"/lldp-oper/interface[name=eth0]/neighbor[name=sw1]/chassis-id":          `"00:00:5e:00:53:01"`,
		"/neighbors-oper/interface[name=eth0]/neighbor[address=192.0.2.2]/state": `["REACHABLE"]`,
	} {
		if got := g.await(path, gpb.GetRequest_STATE, 5*time.Second); got != want {
			t.Errorf("%s = %s, want %s", path, got, want)
		}
	}
	if err := g.set("/vyos/interfaces/dummy[name=dum0]/description", "x"); err != nil {
		t.Errorf("Set: %v", err)
	}
	return g, router
}

func TestInterfaceSubscriptions(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	g := startGateway(t, router)
	const path = "/interfaces-oper/interface"
	g.await(path+"[name=eth0]/oper-state", gpb.GetRequest_STATE, 5*time.Second)
	for _, enc := range []gpb.Encoding{gpb.Encoding_JSON, gpb.Encoding_JSON_IETF, gpb.Encoding_PROTO} {
		t.Run(enc.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, err := g.own.Subscribe(ctx)
			if err != nil {
				t.Fatal(err)
			}
			list := &gpb.SubscriptionList{Prefix: &gpb.Path{Target: testTarget}, Encoding: enc, Mode: gpb.SubscriptionList_STREAM,
				Subscription: []*gpb.Subscription{{Path: gnmitest.Path(path), Mode: gpb.SubscriptionMode_ON_CHANGE, HeartbeatInterval: uint64(time.Second)}}}
			if err := stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: list}}); err != nil {
				t.Fatal(err)
			}
			values := map[string]*gpb.TypedValue{}
			for {
				r, err := stream.Recv()
				if err != nil {
					t.Fatal(err)
				}
				if r.GetSyncResponse() {
					break
				}
				n := r.GetUpdate()
				if n.GetPrefix().GetTarget() != testTarget {
					t.Fatalf("wrong target: %v", n)
				}
				for _, u := range n.Update {
					values[gnmitest.Text(u.Path)] = u.Val
				}
			}
			get, err := g.client.Get(ctx, &gpb.GetRequest{Encoding: enc, Path: []*gpb.Path{gnmitest.Path(path)}})
			if err != nil {
				t.Fatal(err)
			}
			if enc == gpb.Encoding_PROTO {
				n := get.Notification[0]
				if n.GetPrefix().GetTarget() != testTarget || len(n.Update) != len(values) {
					t.Fatalf("Get: %v", n)
				}
				for _, u := range n.Update {
					if !proto.Equal(values[gnmitest.Text(u.Path)], u.Val) {
						t.Errorf("Get differs from Subscribe: %v", u)
					}
				}
				const eth = path + "[name=eth0]/"
				if values[eth+"oper-state"].GetStringVal() != "up" || values[eth+"if-index"].GetUintVal() != 3 ||
					values[eth+"counters/rx-bytes"].GetUintVal() != 18446744073709551615 {
					t.Errorf("typed leaves: %v", values)
				}
				return
			}
			if len(values) != 1 || !proto.Equal(values[path], get.Notification[0].Update[0].Val) {
				t.Errorf("want whole value as in Get %v, got %v", get, values)
			}
		})
	}
}

func TestServesState(t *testing.T) {
	g, router := serveState(t)
	if got := g.models(); got != allModels {
		t.Errorf("models: %s, want %s", got, allModels)
	}
	root := g.get("/", gpb.GetRequest_ALL)
	for _, member := range []string{`{"vyos":{`, `,"interfaces-oper":{`, `,"neighbors-oper":{`, `,"lldp-oper":{`} {
		if !strings.Contains(root, member) {
			t.Errorf("the root has no member %s: %s", member, root)
		}
	}
	if got := g.get("/interfaces-oper/interface[name=eth0]/oper-state", gpb.GetRequest_CONFIG); got != "NotFound" {
		t.Errorf("state asked as CONFIG: %s", got)
	}
	if err := g.set("/interfaces-oper/interface[name=eth0]/oper-state", "down"); status.Code(err) != codes.InvalidArgument {
		t.Errorf("Set of state: %v", err)
	}
	if !strings.Contains(router.Config(), `"dum0":{"description":"x"}`) {
		t.Errorf("the change is not on the router: %s", router.Config())
	}
	if log := g.log.String(); strings.Contains(log, router.Key) || strings.Contains(log, "level=WARN msg=\"cannot read the state\"") {
		t.Errorf("log:\n%s", log)
	}
}

// The state side asks queries only: the fake fails the test on a mutation,
// and the one change the router sees is the Set's.
func TestNoMutation(t *testing.T) {
	_, router := serveState(t)
	if router.Queries() < 11 {
		t.Errorf("%d queries, want those of every area", router.Queries())
	}
	if router.Configures() != 1 {
		t.Errorf("%d changes asked of the router, want the one of the Set", router.Configures())
	}
}

func TestServesWithoutGraphQL(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	router.SetGraphQL(false)
	g := startGateway(t, router)
	const hint = "GraphQL is not enabled on the router (set service https api graphql)"
	testkit.Eventually(t, "the hint", func() bool { return strings.Contains(g.log.String(), hint) })
	// Every area polls at once; two more polls of the interfaces, complete.
	router.AwaitAsked(summaryInterfacesQuery, "", router.Asked(summaryInterfacesQuery, "")+3)
	if got := g.get("/", gpb.GetRequest_ALL); !strings.HasPrefix(got, `{"vyos":{`) || strings.Contains(got, "-oper") {
		t.Errorf("root: %s", got)
	}
	if got := g.get("/interfaces-oper", gpb.GetRequest_ALL); got != "Unavailable" {
		t.Errorf("/interfaces-oper: %s", got)
	}
	if got := g.get("/", gpb.GetRequest_STATE); got != "" {
		t.Errorf("root STATE: %s", got)
	}
	if err := g.set("/vyos/interfaces/dummy[name=dum0]/description", "x"); err != nil {
		t.Errorf("Set: %v", err)
	}
	// Said once for all areas, not for each or at every poll.
	if log := g.log.String(); strings.Count(log, hint) != 1 || strings.Contains(log, "area=") {
		t.Errorf("log:\n%s", log)
	}

	// Enabled while the gateway runs: state appears without a restart.
	router.SetGraphQL(true)
	if got := g.await("/interfaces-oper/interface[name=eth0]/oper-state", gpb.GetRequest_ALL, 3*time.Second); got != `"up"` {
		t.Errorf("oper-state = %s", got)
	}
	g.await("/lldp-oper", gpb.GetRequest_ALL, 8*time.Second)
	if root := g.get("/", gpb.GetRequest_ALL); !strings.Contains(root, `,"interfaces-oper":{`) || !strings.Contains(root, `,"lldp-oper":{`) {
		t.Errorf("root after GraphQL is enabled: %s", root)
	}
	// Said once the last area is read, which may poll at the same time as
	// LLDP.
	const again = "the router answers state queries again"
	testkit.Eventually(t, "the end of the fault", func() bool { return strings.Contains(g.log.String(), again) })
	if log := g.log.String(); strings.Count(log, again) != 1 || strings.Count(log, hint) != 1 {
		t.Errorf("log after GraphQL is enabled:\n%s", log)
	}
}

func TestStateOff(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	g := startGateway(t, router, "state-poll", "0")
	if got := g.models(); got != "vyos vyos-gnmi-gateway vyos-gnmi-gateway-oper" {
		t.Errorf("models: %s", got)
	}
	if router.Queries() != 0 {
		t.Errorf("%d queries with state off", router.Queries())
	}
}

func TestStateDoesNotBlockSet(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	router.OnQuery = func(string, string) { <-release }
	g := startGateway(t, router)
	testkit.Eventually(t, "queries of three areas waiting", func() bool { return router.Queries() >= 3 })
	start := time.Now()
	if err := g.set("/vyos/interfaces/dummy[name=dum0]/description", "x"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := g.get("/vyos/interfaces/dummy[name=dum0]/description", gpb.GetRequest_CONFIG); got != `"x"` {
		t.Errorf("description = %s", got)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the change took %v behind state queries", took)
	}
}

// Capabilities names the models of the state areas only while a router polls
// state: a Set of the gateway's own model turns that on and off.
func TestCapabilitiesOfState(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	setState(router)
	g := startGateway(t, router, "state-poll", "0")
	const own = "vyos vyos-gnmi-gateway vyos-gnmi-gateway-oper"
	if got := g.models(); got != own {
		t.Errorf("models with state off: %s", got)
	}
	if err := g.setOwn("/gateway/defaults/state-poll", "1s"); err != nil {
		t.Fatalf("state on: %v", err)
	}
	if got := g.await("/interfaces-oper/interface[name=eth0]/oper-state", gpb.GetRequest_STATE, 5*time.Second); got != `"up"` {
		t.Errorf("oper-state with state on: %s", got)
	}
	if got := g.models(); got != allModels {
		t.Errorf("models with state on: %s, want %s", got, allModels)
	}
	if err := g.setOwn("/gateway/defaults/state-poll", "0"); err != nil {
		t.Fatalf("state off: %v", err)
	}
	if got := g.models(); got != own {
		t.Errorf("models with state off again: %s", got)
	}
}

// A router reached over HTTP is warned of; one over HTTPS is not.
func TestRouterCleartextWarned(t *testing.T) {
	const warning = "over HTTP"
	for _, scheme := range []string{"http", "https"} {
		secrets := t.TempDir()
		settings := t.TempDir()
		targettest.WriteSettings(t, settings, secrets, targettest.Shared("state-poll", "0"), targettest.Router{Name: testTarget, URL: scheme + "://" + vyosfake.RefusingAddr(t), Key: "k"})
		var log testkit.Buffer
		serve(t, []string{"-tls", t.TempDir(), "-settings", settings, "-secrets", secrets}, &log)
		if warned := strings.Contains(log.String(), warning); warned != (scheme == "http") {
			t.Errorf("%s: warned %t:\n%s", scheme, warned, log.String())
		}
	}
}

// A change of the router's key the gateway signs in with switches the
// gateway to it, keeps it in the secrets, and a later change of the targets
// starts the router with it.
func TestOwnKeyRotated(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{}`)
	router.SetConfig(`{"system":{"host-name":"r","config-management":{"commit-confirm":{"action":"reload"}}},` +
		`"service":{"https":{"api":{"keys":{"id":{"gnmi":{"key":"` + router.Key + `"}}}}}}}`)
	secrets := t.TempDir()
	tlsDir, creds := targettest.NewTLS(t)
	args := withRouter(t, router, targettest.Shared("state-poll", "0"), []string{"-tls", tlsDir, "-listen", "127.0.0.1:0", "-secrets", secrets})
	r := gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		return Run(ctx, args, log, func(a, _ net.Addr) { ready(a) })
	}, append(targettest.Target(testTarget), grpc.WithTransportCredentials(creds))...)
	conn, err := grpc.NewClient(r.Conn.Target(), grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	g := &gateway{t: t, client: r.Client, own: gpb.NewGNMIClient(conn), log: r.Log}
	g.await("/vyos/system/host-name", gpb.GetRequest_ALL, 5*time.Second)
	router.Restarting = 2
	if err := g.set("/vyos/service/https/api/keys/id[name=gnmi]/key", "rotated-key"); err != nil {
		t.Fatalf("%v\n%s", err, g.log.String())
	}
	if kept, err := os.ReadFile(filepath.Join(secrets, targettest.APIKeyPrefix+testTarget)); err != nil || string(kept) != "rotated-key" {
		t.Errorf("the secrets hold %q, %v", kept, err)
	}
	if err := g.setOwn("/gateway/target[name="+testTarget+"]/reread", "1m"); err != nil {
		t.Fatal(err)
	}
	g.await("/vyos/system/host-name", gpb.GetRequest_ALL, 5*time.Second)
	if err := g.set("/vyos/system/host-name", "r2"); err != nil {
		t.Errorf("a change after the router started again: %v", err)
	}
}
