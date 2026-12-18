package gateway

import (
	"errors"
	"io"
	"maps"
	"slices"
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	apb "github.com/openconfig/gnsi/authz"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// policy lets root call everything and telegraf Capabilities, and ansible
// Capabilities when also is true.
func policy(also bool) string {
	text := `{"name": "lab", "allow_rules": [
		{"name": "root", "source": {"principals": ["root"]}},
		{"name": "telegraf", "source": {"principals": ["telegraf"]}, "request": {"paths": ["/gnmi.gNMI/Capabilities"]}}`
	if also {
		text += `,
		{"name": "ansible", "source": {"principals": ["ansible"]}, "request": {"paths": ["/gnmi.gNMI/Capabilities"]}}`
	}
	return text + "]}"
}

// rotating starts a Rotate as root and uploads the policy of the version.
func rotating(t *testing.T, addr tlsGateway, version, text string, force bool) (grpc.BidiStreamingClient[apb.RotateAuthzRequest, apb.RotateAuthzResponse], error) {
	t.Helper()
	stream, err := apb.NewAuthzClient(connect(t, addr, tokenAdmin)).Rotate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	up := &apb.UploadRequest{Version: version, CreatedOn: 1700000000, Policy: text}
	if err := stream.Send(&apb.RotateAuthzRequest{ForceOverwrite: force, RotateRequest: &apb.RotateAuthzRequest_UploadRequest{UploadRequest: up}}); err != nil {
		t.Fatal(err)
	}
	_, err = stream.Recv()
	return stream, err
}

func finalize(t *testing.T, stream grpc.BidiStreamingClient[apb.RotateAuthzRequest, apb.RotateAuthzResponse]) {
	t.Helper()
	if err := stream.Send(&apb.RotateAuthzRequest{RotateRequest: &apb.RotateAuthzRequest_FinalizeRotation{FinalizeRotation: &apb.FinalizeRequest{}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("after finalize_rotation: %v", err)
	}
}

// capabilities is the code of a Capabilities as the caller of token.
func capabilities(t *testing.T, addr tlsGateway, token string) codes.Code {
	t.Helper()
	_, err := gpb.NewGNMIClient(connect(t, addr, token)).Capabilities(t.Context(), &gpb.CapabilityRequest{})
	return status.Code(err)
}

func TestAuthz(t *testing.T) {
	dir := t.TempDir()
	addr := gnsiGateway(t, dir)
	authz := apb.NewAuthzClient(connect(t, addr, tokenAdmin))
	probe := func(user, rpc string) (apb.ProbeResponse_Action, string) {
		t.Helper()
		resp, err := authz.Probe(t.Context(), &apb.ProbeRequest{User: user, Rpc: rpc})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetAction(), resp.GetVersion()
	}

	if _, err := authz.Get(t.Context(), &apb.GetRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("Get without a policy: %v", err)
	}
	if a, v := probe("telegraf", gpb.GNMI_Set_FullMethodName); a != apb.ProbeResponse_ACTION_DENY || v != "" {
		t.Errorf("Probe of Set by the read-only role: %v %q", a, v)
	}
	if a, _ := probe("ansible", gpb.GNMI_Set_FullMethodName); a != apb.ProbeResponse_ACTION_PERMIT {
		t.Errorf("Probe of Set by the read-write role: %v", a)
	}
	if _, err := apb.NewAuthzClient(connect(t, addr, tokenWrite)).Get(t.Context(), &apb.GetRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Get as read-write: %v", err)
	}

	stream, err := rotating(t, addr, "v1", policy(false), false)
	if err != nil {
		t.Fatal(err)
	}
	// In force before it is finalized, for the client to test.
	if c := capabilities(t, addr, tokenWrite); c != codes.PermissionDenied {
		t.Errorf("Capabilities of ansible under v1: %v", c)
	}
	if _, err := rotating(t, addr, "v9", policy(true), false); status.Code(err) != codes.Unavailable {
		t.Errorf("a second Rotate: %v", err)
	}
	finalize(t, stream)
	if got, err := authz.Get(t.Context(), &apb.GetRequest{}); err != nil || got.GetVersion() != "v1" || got.GetPolicy() != policy(false) || got.GetCreatedOn() != 1700000000 {
		t.Errorf("Get: %v %v", got, err)
	}
	if a, v := probe("telegraf", gpb.GNMI_Capabilities_FullMethodName); a != apb.ProbeResponse_ACTION_PERMIT || v != "v1" {
		t.Errorf("Probe under v1: %v %q", a, v)
	}

	if _, err := rotating(t, addr, "v1", policy(true), false); status.Code(err) != codes.AlreadyExists {
		t.Errorf("Rotate to the version in force: %v", err)
	}
	if _, err := rotating(t, addr, "v2", `{"name": "x", "allow_rules": [{"name": "a", "unknown": 1}]}`, false); status.Code(err) != codes.InvalidArgument {
		t.Errorf("Rotate to a policy that is not one: %v", err)
	}
	stream, err = rotating(t, addr, "v1", policy(true), true)
	if err != nil {
		t.Fatal(err)
	}
	if c := capabilities(t, addr, tokenWrite); c != codes.OK {
		t.Errorf("Capabilities of ansible under the upload: %v", c)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Aborted {
		t.Errorf("a Rotate that ends without finalize_rotation: %v", err)
	}
	if c := capabilities(t, addr, tokenWrite); c != codes.PermissionDenied {
		t.Errorf("Capabilities of ansible after the roll back: %v", c)
	}

	again := gnsiGateway(t, dir)
	if c := capabilities(t, again, tokenWrite); c != codes.PermissionDenied {
		t.Errorf("Capabilities of ansible after a restart: %v", c)
	}
	if c := capabilities(t, again, tokenRead); c != codes.OK {
		t.Errorf("Capabilities of telegraf after a restart: %v", c)
	}
}

// Under a policy, a targeted method is decided once it names its target:
// every one refuses a caller the policy lets do nothing on a router, and
// nothing reaches the router.
func TestAuthzTargeted(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	addr := gnsiServing(t, router, t.TempDir())
	stream, err := rotating(t, addr, "v1", `{"name": "authz only", "allow_rules": [
		{"name": "root", "source": {"principals": ["root"]}, "request": {"paths": ["/gnsi.authz.v1.Authz/*"]}}]}`, false)
	if err != nil {
		t.Fatal(err)
	}
	finalize(t, stream)
	conn := connect(t, addr, tokenAdmin)
	subscribe := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Subscription: []*gpb.Subscription{{Path: gnmitest.Path("/vyos")}}}}}
	requests := map[string]any{gpb.GNMI_Get_FullMethodName: &gpb.GetRequest{}, gpb.GNMI_Set_FullMethodName: &gpb.SetRequest{}, gpb.GNMI_Subscribe_FullMethodName: subscribe}
	methods := slices.Sorted(maps.Keys(targeted()))
	if len(methods) < 10 {
		t.Fatalf("targeted methods: %v", methods)
	}
	for _, method := range methods {
		req, ok := requests[method]
		if !ok {
			req = &emptypb.Empty{}
		}
		s, err := conn.NewStream(t.Context(), &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, method)
		if err == nil {
			err = s.SendMsg(req)
		}
		if err == nil {
			err = s.CloseSend()
		}
		for err == nil {
			err = s.RecvMsg(&emptypb.Empty{})
		}
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: %v", method, err)
		}
	}
	if router.Configures() != 0 || router.Reboots() != 0 || router.ScheduledReboot() != 0 || len(router.Probes()) != 0 {
		t.Errorf("the router was asked: %d configures, %d reboots, %d scheduled, probes %v",
			router.Configures(), router.Reboots(), router.ScheduledReboot(), router.Probes())
	}
}
