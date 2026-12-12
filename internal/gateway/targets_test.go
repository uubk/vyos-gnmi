package gateway

import (
	"context"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gnoi/system"
	acpb "github.com/openconfig/gnsi/acctz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/gnxi-kit/testkit"
	"github.com/uubk/vyos-gnmi/internal/targettest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// One gateway serves two routers: each call reaches the router it names,
// one that names none the gateway's own model, and one that names a router
// the gateway does not serve none.
func TestTargets(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	two := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"two"}}`)
	down := vyosfake.RefusingAddr(t)
	secrets := t.TempDir()
	shared := targettest.Shared("guard", "0", "reread", "50ms", "state-poll", "0")
	settings := t.TempDir()
	targettest.WriteSettings(t, settings, secrets, shared, targettest.Router{Name: "one", URL: one.URL, Key: one.Key}, targettest.Router{Name: "two", URL: two.URL, Key: two.Key},
		targettest.Router{Name: "down", URL: "https://" + down, Key: "key-down-41fa"})
	g := gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		return Run(ctx, []string{"-insecure", "-listen", "127.0.0.1:0", "-settings", settings, "-secrets", secrets}, log, func(a, _ net.Addr) { ready(a) })
	})
	c, ctx := g.Client, t.Context()
	host := func(target string) *gpb.GetRequest {
		return &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}}
	}
	for _, name := range []string{"one", "two"} {
		var resp *gpb.GetResponse
		testkit.Eventually(t, "the host-name of "+name, func() bool {
			var err error
			resp, err = c.Get(ctx, host(name))
			return err == nil
		})
		if got := gnmitest.Value(resp.Notification[0].Update[0].Val); got != `"`+name+`"` || resp.Notification[0].GetPrefix().GetTarget() != name {
			t.Errorf("Get of %s: %s, prefix %v", name, got, resp.Notification[0].GetPrefix())
		}
	}

	_, err := c.Set(ctx, &gpb.SetRequest{Prefix: &gpb.Path{Target: "two"}, Update: []*gpb.Update{{
		Path: gnmitest.Path("/vyos/system/host-name"), Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "two-b"}},
	}}})
	if err != nil {
		t.Fatalf("Set on two: %v", err)
	}
	if !strings.Contains(two.Config(), `"two-b"`) || !strings.Contains(one.Config(), `"host-name":"one"`) {
		t.Errorf("after a Set on two: one %s, two %s", one.Config(), two.Config())
	}

	stream, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Prefix: &gpb.Path{Target: "one"}, Mode: gpb.SubscriptionList_ONCE, Subscription: []*gpb.Subscription{{Path: gnmitest.Path("/vyos/system/host-name")}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if resp, err := stream.Recv(); err != nil || resp.GetUpdate().GetPrefix().GetTarget() != "one" || gnmitest.Value(resp.GetUpdate().GetUpdate()[0].GetVal()) != `"one"` {
		t.Errorf("Subscribe to one: %v %v", resp, err)
	}

	caps, err := c.Capabilities(ctx, &gpb.CapabilityRequest{})
	var names []string
	for _, m := range caps.GetSupportedModels() {
		names = append(names, m.GetName())
	}
	if err != nil || !slices.Equal(names, []string{"vyos", "vyos-gnmi-gateway", "vyos-gnmi-gateway-oper"}) {
		t.Errorf("Capabilities without a target: %v %v", names, err)
	}

	gateway := func(path string) (string, error) {
		resp, err := c.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path(path)}})
		if err != nil {
			return "", err
		}
		return gnmitest.Value(resp.Notification[0].Update[0].Val), nil
	}
	config, err := gateway("/gateway")
	want := `{"defaults":{"reread":"50ms","guard":"0","state-poll":"0"},"target":[{"name":"one","address":"` + one.URL + `","api-key":"redacted","tls-insecure":true},` +
		`{"name":"two","address":"` + two.URL + `","api-key":"redacted","tls-insecure":true},` +
		`{"name":"down","address":"https://` + down + `","api-key":"redacted","tls-insecure":true}]}`
	if err != nil || config != want {
		t.Errorf("the gateway's targets:\n%s %v\nwant\n%s", config, err, want)
	}
	for _, secret := range []string{one.Key, two.Key, "key-down-41fa"} {
		if strings.Contains(config, secret) {
			t.Errorf("the gateway's targets hold the secret %q", secret)
		}
	}
	testkit.Eventually(t, "the status of down", func() bool {
		v, err := gateway("/gateway-oper/target[name=down]/reachable")
		return err == nil && v == "false"
	})
	if v, err := gateway("/gateway-oper/target[name=down]/error"); err != nil || v == "" {
		t.Errorf("the error of down: %s %v", v, err)
	}
	if v, err := gateway("/gateway-oper/target[name=one]/software-version"); err != nil || v != `"`+vyos.Pinned().Pin.Version+`"` {
		t.Errorf("the version of one: %s %v", v, err)
	}
	if v, err := gateway("/gateway-oper/target[name=two]/reachable"); err != nil || v != "true" {
		t.Errorf("two reachable: %s %v", v, err)
	}
	two.SetDown(true)
	testkit.Eventually(t, "two going down", func() bool {
		v, err := gateway("/gateway-oper/target[name=two]/reachable")
		return err == nil && v == "false"
	})
	two.SetDown(false)
	named := func(target string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, auth.TargetKey, target)
	}
	refused := []struct {
		name string
		call func() error
		code codes.Code
	}{
		{"Get of a router's path without a target", func() error { _, err := c.Get(ctx, host("")); return err }, codes.NotFound},
		{"PROTO Get of the gateway", func() error {
			_, err := c.Get(ctx, &gpb.GetRequest{Encoding: gpb.Encoding_PROTO})
			return err
		}, codes.Unimplemented},
		{"Get of an unknown target", func() error { _, err := c.Get(ctx, host("three")); return err }, codes.NotFound},
		{"Get with the target in the metadata only", func() error { _, err := c.Get(named("one"), host("")); return err }, codes.InvalidArgument},
		{"Get with two targets", func() error { _, err := c.Get(named("one"), host("two")); return err }, codes.InvalidArgument},
		{"Get with a target in the path", func() error {
			req := host("one")
			req.Path[0].Target = "two"
			_, err := c.Get(ctx, req)
			return err
		}, codes.InvalidArgument},
		{"Subscribe to a router's path without a target", func() error {
			s, err := c.Subscribe(ctx)
			if err != nil {
				return err
			}
			if err := s.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
				Mode: gpb.SubscriptionList_ONCE, Subscription: []*gpb.Subscription{{Path: gnmitest.Path("/vyos/system/host-name")}}}}}); err != nil {
				return err
			}
			_, err = s.Recv()
			return err
		}, codes.NotFound},
		{"Reboot without a target", func() error {
			_, err := spb.NewSystemClient(g.Conn).Reboot(ctx, &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(time.Minute)})
			return err
		}, codes.InvalidArgument},
		{"Reboot with the metadata twice", func() error {
			ctx := metadata.AppendToOutgoingContext(named("two"), auth.TargetKey, "one")
			_, err := spb.NewSystemClient(g.Conn).Reboot(ctx, &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(time.Minute)})
			return err
		}, codes.InvalidArgument},
		{"Get with the metadata twice", func() error {
			_, err := c.Get(metadata.AppendToOutgoingContext(named("one"), auth.TargetKey, "two"), host("one"))
			return err
		}, codes.InvalidArgument},
		{"Reboot of an unknown target", func() error {
			_, err := spb.NewSystemClient(g.Conn).Reboot(named("three"), &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(time.Minute)})
			return err
		}, codes.NotFound},
	}
	for _, r := range refused {
		if err := r.call(); status.Code(err) != r.code {
			t.Errorf("%s: %v, want %v", r.name, err, r.code)
		}
	}
	if _, err := spb.NewSystemClient(g.Conn).Reboot(named("two"), &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(5 * time.Minute)}); err != nil {
		t.Fatalf("Reboot of two: %v", err)
	}
	if one.ScheduledReboot() != 0 || two.ScheduledReboot() != 5 {
		t.Errorf("reboots scheduled: one %d, two %d minutes", one.ScheduledReboot(), two.ScheduledReboot())
	}
}

// A caller whose line names targets reaches those alone, an Authz policy
// decides by the target, and Acctz records it.
func TestTargetsAuthorized(t *testing.T) {
	const tokenOps = "tok-ops-5a2c71"
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	two := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"two"}}`)
	secrets := credentialsFile(t, "token root admin "+tokenAdmin, "token ops admin "+tokenOps+" targets=one")
	settings := targettest.Settings(t, secrets, targettest.Router{Name: "one", URL: one.URL, Key: one.Key}, targettest.Router{Name: "two", URL: two.URL, Key: two.Key})
	// This -settings takes the place of the one serving gives.
	addr := serving(t, one, []string{"-insecure", "-secrets", secrets, "-settings", settings}, &testkit.Buffer{})
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearerToken(tokenOps)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := t.Context()
	get := func(target string) error {
		_, err := gpb.NewGNMIClient(conn).Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}})
		return err
	}
	testkit.Eventually(t, "the first read of one", func() bool { return get("one") == nil })
	if err := get(""); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Get of the gateway by a caller of one: %v", err)
	}
	if err := get("two"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Get of two by a caller of one: %v", err)
	}
	for _, target := range []string{"one", "two"} {
		resp, err := gpb.NewGNMIClient(conn).Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Encoding: gpb.Encoding_PROTO,
			Type: gpb.GetRequest_CONFIG, Path: []*gpb.Path{gnmitest.Path(hostNamePath)}})
		if target == "two" {
			if status.Code(err) != codes.PermissionDenied {
				t.Errorf("PROTO Get of two by a caller of one: %v", err)
			}
		} else if err != nil || resp.Notification[0].Update[0].Val.GetStringVal() != target {
			t.Errorf("PROTO Get of one: %v %v", resp, err)
		}
	}
	reboot := func(target string) error {
		_, err := spb.NewSystemClient(conn).Reboot(metadata.AppendToOutgoingContext(ctx, auth.TargetKey, target),
			&spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(5 * time.Minute)})
		return err
	}
	if err := reboot(""); status.Code(err) != codes.InvalidArgument {
		t.Errorf("Reboot of no target by a caller of one: %v", err)
	}
	if err := reboot("two"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Reboot of two by a caller of one: %v", err)
	}
	if err := reboot("one"); err != nil {
		t.Errorf("Reboot of one: %v", err)
	}
	if one.ScheduledReboot() != 5 || two.ScheduledReboot() != 0 {
		t.Errorf("reboots scheduled: one %d, two %d minutes", one.ScheduledReboot(), two.ScheduledReboot())
	}

	records, err := acpb.NewAcctzStreamClient(connect(t, addr, tokenAdmin)).RecordSubscribe(ctx, &acpb.RecordRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for {
		r, err := records.Recv()
		if err != nil {
			t.Fatalf("no record of the Get of two: %v", err)
		}
		if svc := r.GetGrpcService(); svc.GetRpcName() == gpb.GNMI_Get_FullMethodName && r.GetComponentName() == "two" {
			if svc.GetAuthz().GetStatus() != acpb.AuthzDetail_AUTHZ_STATUS_DENY || r.GetSessionInfo().GetUser().GetIdentity() != "ops" {
				t.Errorf("the record of the Get of two: %v", r)
			}
			break
		}
	}

	stream, err := rotating(t, addr, "v1", `{"name": "targets", "allow_rules": [
		{"name": "root", "source": {"principals": ["root"]}},
		{"name": "ops", "source": {"principals": ["ops"]}, "request": {"headers": [{"key": "x-gnoi-target", "values": ["two"]}]}}]}`, false)
	if err != nil {
		t.Fatal(err)
	}
	finalize(t, stream)
	if err := get("one"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Get of one under the policy: %v", err)
	}
	if err := get("two"); err != nil {
		t.Errorf("Get of two under the policy: %v", err)
	}
}
