package gateway

import (
	"os"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	acpb "github.com/openconfig/gnsi/acctz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/gnxi-kit/testkit"
	"github.com/uubk/vyos-gnmi/internal/targettest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// connect is a connection to addr whose calls carry token and name the
// test's target.
func connect(t *testing.T, addr, token string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(addr, append(targettest.Target(testTarget), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearerToken(token)))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// gnsiGateway serves gNSI, keeping what it is given in dir, with the
// credentials of credentialsFile and tokenAdmin as root.
func gnsiGateway(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gnsiServing(t, vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`), dir, args...)
}

// gnsiServing is gnsiGateway for router.
func gnsiServing(t *testing.T, router *vyosfake.Router, dir string, args ...string) string {
	t.Helper()
	// The secrets stay with the settings, so a gateway started again on dir
	// finds the API key of its router.
	creds := dir + ".secrets"
	if _, err := os.Stat(creds); err != nil {
		if err := os.Rename(credentialsFile(t, "token root admin "+tokenAdmin), creds); err != nil {
			t.Fatal(err)
		}
	}
	return serving(t, router, append([]string{"-insecure", "-secrets", creds, "-settings", dir}, args...), &testkit.Buffer{})
}

// Acctz records the calls let in and refused, with their callers, and a
// collector gets those after the time it asks for, then each new call.
func TestAcctz(t *testing.T) {
	addr := gnsiGateway(t, t.TempDir())
	get := &gpb.GetRequest{Path: []*gpb.Path{{Elem: []*gpb.PathElem{{Name: "vyos"}}}}}
	testkit.Eventually(t, "the first read", func() bool {
		_, err := gpb.NewGNMIClient(connect(t, addr, tokenAdmin)).Get(t.Context(), get)
		return err == nil
	})
	time.Sleep(time.Millisecond)
	from := &acpb.RecordRequest{Timestamp: timestamppb.Now()}
	if _, err := gpb.NewGNMIClient(connect(t, addr, tokenRead)).Get(t.Context(), get); err != nil {
		t.Fatal(err)
	}
	if _, err := gpb.NewGNMIClient(connect(t, addr, tokenRead)).Set(t.Context(), &gpb.SetRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Set as read-only: %v", err)
	}
	refused, err := acpb.NewAcctzStreamClient(connect(t, addr, tokenWrite)).RecordSubscribe(t.Context(), from)
	if err == nil {
		_, err = refused.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("RecordSubscribe as read-write: %v", err)
	}
	stream, err := acpb.NewAcctzStreamClient(connect(t, addr, tokenAdmin)).RecordSubscribe(t.Context(), from)
	if err != nil {
		t.Fatal(err)
	}
	next := func() *acpb.RecordResponse {
		t.Helper()
		r, err := stream.Recv()
		if err != nil {
			t.Fatalf("RecordSubscribe: %v", err)
		}
		return r
	}
	want := []struct {
		rpc, user string
		authz     acpb.AuthzDetail_AuthzStatus
	}{
		{gpb.GNMI_Get_FullMethodName, "telegraf", acpb.AuthzDetail_AUTHZ_STATUS_PERMIT},
		{gpb.GNMI_Set_FullMethodName, "telegraf", acpb.AuthzDetail_AUTHZ_STATUS_DENY},
		{acpb.AcctzStream_RecordSubscribe_FullMethodName, "ansible", acpb.AuthzDetail_AUTHZ_STATUS_DENY},
		{acpb.AcctzStream_RecordSubscribe_FullMethodName, "root", acpb.AuthzDetail_AUTHZ_STATUS_PERMIT},
	}
	for i, w := range want {
		r := next()
		svc := r.GetGrpcService()
		if svc.GetRpcName() != w.rpc || r.GetSessionInfo().GetUser().GetIdentity() != w.user || svc.GetAuthz().GetStatus() != w.authz ||
			svc.GetServiceType() == acpb.GrpcService_GRPC_SERVICE_TYPE_UNSPECIFIED || r.GetSessionInfo().GetRemoteAddress() != "127.0.0.1" {
			t.Errorf("record %d: %v, want %+v", i, r, w)
		}
		if i == 0 {
			var got gpb.GetRequest
			if err := svc.GetProtoVal().UnmarshalTo(&got); err != nil || got.GetPath()[0].GetElem()[0].GetName() != "vyos" {
				t.Errorf("payload of the Get: %v %v", svc.GetPayload(), err)
			}
		}
	}
	if _, err := gpb.NewGNMIClient(connect(t, addr, tokenWrite)).Capabilities(t.Context(), &gpb.CapabilityRequest{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan *acpb.RecordResponse, 1)
	go func() {
		if r, err := stream.Recv(); err == nil {
			done <- r
		}
	}()
	select {
	case r := <-done:
		if r.GetGrpcService().GetRpcName() != gpb.GNMI_Capabilities_FullMethodName || r.GetSessionInfo().GetUser().GetRole() != "read-write" {
			t.Errorf("the new record: %v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new call is not recorded")
	}
}

// A Set of the gateway's own model carries API keys: its record has no
// payload. A Set of a router's has one.
func TestAcctzGatewaySet(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	addr := gnsiServing(t, router, t.TempDir())
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearerToken(tokenAdmin)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	from := &acpb.RecordRequest{Timestamp: timestamppb.Now()}
	key := router.Key
	set := func(target, path, json string) {
		t.Helper()
		_, err := gpb.NewGNMIClient(conn).Set(t.Context(), &gpb.SetRequest{Prefix: &gpb.Path{Target: target}, Update: []*gpb.Update{{
			Path: gnmitest.Path(path), Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(json)}}}}})
		if err != nil {
			t.Fatalf("Set on %q: %v", target, err)
		}
	}
	set("", "/gateway/target[name=other]", `{"address":"`+router.URL+`","api-key":"`+key+`","tls-insecure":true}`)
	testkit.Eventually(t, "the first read of other", func() bool {
		_, err := gpb.NewGNMIClient(conn).Get(t.Context(), &gpb.GetRequest{Prefix: &gpb.Path{Target: "other"}, Path: []*gpb.Path{gnmitest.Path("/vyos")}})
		return err == nil
	})
	set("other", "/vyos/system/host-name", `"r2"`)
	stream, err := acpb.NewAcctzStreamClient(conn).RecordSubscribe(t.Context(), from)
	if err != nil {
		t.Fatal(err)
	}
	var sets []*acpb.GrpcService
	for len(sets) < 2 {
		r, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if svc := r.GetGrpcService(); svc.GetRpcName() == gpb.GNMI_Set_FullMethodName {
			if strings.Contains(prototext.Format(r), key) {
				t.Errorf("the record holds the API key: %v", r)
			}
			sets = append(sets, svc)
		}
	}
	if sets[0].GetPayload() != nil || sets[1].GetProtoVal() == nil {
		t.Errorf("payloads: of the gateway %v, of the router %v", sets[0].GetPayload(), sets[1].GetPayload())
	}
}
