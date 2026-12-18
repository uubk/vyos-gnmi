package gnoi_test

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"testing"
	"time"

	cpb "github.com/openconfig/gnoi/common"
	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/uubk/vyos-gnmi/v2/gnoi"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// router records what it is asked and answers with err; it has scheduled
// shutdown, and its probes answer pinged and traced.
type router struct {
	calls    []string
	err      error
	shutdown *vyosapi.Shutdown
	pinged   *vyosapi.Pinged
	traced   *vyosapi.Traced
}

func (r *router) Install(_ context.Context, url, version string, activate bool) (string, error) {
	r.calls = append(r.calls, "install "+url+" "+version+map[bool]string{true: " activate"}[activate])
	return "image", r.err
}

func (r *router) Activate(_ context.Context, name string, noReboot bool) error {
	r.calls = append(r.calls, "activate "+name+map[bool]string{true: " no-reboot"}[noReboot])
	return r.err
}

func (r *router) Reboot(_ context.Context, delay time.Duration, force bool) error {
	r.calls = append(r.calls, "reboot in "+delay.String()+map[bool]string{true: " force"}[force])
	return r.err
}

func (r *router) ScheduledShutdown(context.Context) (*vyosapi.Shutdown, error) {
	r.calls = append(r.calls, "scheduled")
	return r.shutdown, r.err
}

func (r *router) CancelReboot(context.Context) error {
	r.calls = append(r.calls, "cancel")
	return r.err
}

func (r *router) Ping(_ context.Context, host string, count int, vrf string) (*vyosapi.Pinged, error) {
	r.calls = append(r.calls, fmt.Sprintf("ping %s %d %s", host, count, vrf))
	return r.pinged, r.err
}

func (r *router) Traceroute(_ context.Context, host, vrf string) (*vyosapi.Traced, error) {
	r.calls = append(r.calls, fmt.Sprintf("traceroute %s %s", host, vrf))
	return r.traced, r.err
}

func (r *router) Running(context.Context) (string, error) {
	r.calls = append(r.calls, "running")
	return "v1", r.err
}

func serve(t *testing.T, r *router) *grpc.ClientConn {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	b := gnoi.New("r1", r, slog.New(slog.DiscardHandler))
	spb.RegisterSystemServer(srv, b.System)
	ospb.RegisterOSServer(srv, b.OS)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func pkg(p *spb.Package) *spb.SetPackageRequest {
	return &spb.SetPackageRequest{Request: &spb.SetPackageRequest_Package{Package: p}}
}

func remote(protocol cpb.RemoteDownload_Protocol, path string) *cpb.RemoteDownload {
	return &cpb.RemoteDownload{Protocol: protocol, Path: path}
}

var hash = &spb.SetPackageRequest{Request: &spb.SetPackageRequest_Hash{Hash: &tpb.HashType{Method: tpb.HashType_SHA256, Hash: make([]byte, 32)}}}

func TestSetPackage(t *testing.T) {
	https := remote(cpb.RemoteDownload_HTTPS, "example.org/vyos.iso")
	cases := []struct {
		name string
		reqs []*spb.SetPackageRequest
		err  error
		code codes.Code
		// call is what the router is asked, "" for nothing.
		call string
	}{
		{name: "a path without scheme", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{Version: "v1", Activate: true, RemoteDownload: https}), hash},
			call: "install https://example.org/vyos.iso v1 activate"},
		{name: "a URL", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: remote(cpb.RemoteDownload_HTTP, "http://192.0.2.9:8080/a.iso")}), hash},
			call: "install http://192.0.2.9:8080/a.iso "},
		{name: "the router fails", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: https}), hash},
			err: status.Error(codes.FailedPrecondition, "no"), code: codes.FailedPrecondition, call: "install https://example.org/vyos.iso "},
		{name: "no remote download", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{Filename: "/tmp/a.iso"})}, code: codes.Unimplemented},
		{name: "SCP", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: remote(cpb.RemoteDownload_SCP, "host:/a.iso")})}, code: codes.Unimplemented},
		{name: "credentials", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: &cpb.RemoteDownload{Protocol: cpb.RemoteDownload_HTTPS, Path: "example.org/a.iso",
			Credentials: &tpb.Credentials{Username: "u"}}})}, code: codes.Unimplemented},
		{name: "a VRF", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: &cpb.RemoteDownload{Protocol: cpb.RemoteDownload_HTTPS, Path: "example.org/a.iso",
			SourceVrf: "mgmt"}})}, code: codes.Unimplemented},
		{name: "a URL of another protocol", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: remote(cpb.RemoteDownload_HTTPS, "http://example.org/a.iso")})}, code: codes.InvalidArgument},
		{name: "no host", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: remote(cpb.RemoteDownload_HTTPS, "/a.iso")})}, code: codes.InvalidArgument},
		{name: "no hash", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: https})}, code: codes.InvalidArgument},
		{name: "contents", reqs: []*spb.SetPackageRequest{pkg(&spb.Package{RemoteDownload: https}), {Request: &spb.SetPackageRequest_Contents{Contents: []byte("x")}}, hash},
			code: codes.InvalidArgument},
		{name: "a hash first", reqs: []*spb.SetPackageRequest{hash}, code: codes.InvalidArgument},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &router{err: c.err}
			stream, err := spb.NewSystemClient(serve(t, r)).SetPackage(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, req := range c.reqs {
				if err := stream.Send(req); err != nil {
					break
				}
			}
			_, err = stream.CloseAndRecv()
			if status.Code(err) != c.code {
				t.Errorf("err = %v, want %v", err, c.code)
			}
			if want := []string{c.call}; c.call == "" && len(r.calls) > 0 || c.call != "" && (len(r.calls) != 1 || r.calls[0] != want[0]) {
				t.Errorf("the router was asked %q, want %q", r.calls, c.call)
			}
		})
	}
}

func TestActivate(t *testing.T) {
	cases := []struct {
		name string
		req  *ospb.ActivateRequest
		err  error
		// errType is the ActivateError, -1 for ActivateOK; code that of a
		// call that fails.
		errType ospb.ActivateError_Type
		code    codes.Code
		call    string
	}{
		{name: "with reboot", req: &ospb.ActivateRequest{Version: "v2"}, errType: -1, call: "activate v2"},
		{name: "without reboot", req: &ospb.ActivateRequest{Version: "v2", NoReboot: true}, errType: -1, call: "activate v2 no-reboot"},
		{name: "an image the router lacks", req: &ospb.ActivateRequest{Version: "v9"}, err: status.Error(codes.NotFound, "none"),
			errType: ospb.ActivateError_NON_EXISTENT_VERSION, call: "activate v9"},
		{name: "no version", req: &ospb.ActivateRequest{}, errType: ospb.ActivateError_NON_EXISTENT_VERSION},
		{name: "the standby supervisor", req: &ospb.ActivateRequest{Version: "v2", StandbySupervisor: true}, errType: ospb.ActivateError_NOT_SUPPORTED_ON_BACKUP},
		{name: "the router fails", req: &ospb.ActivateRequest{Version: "v2"}, err: status.Error(codes.Unavailable, "down"), code: codes.Unavailable, call: "activate v2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &router{err: c.err}
			resp, err := ospb.NewOSClient(serve(t, r)).Activate(t.Context(), c.req)
			if status.Code(err) != c.code {
				t.Fatalf("err = %v, want %v", err, c.code)
			}
			switch {
			case err != nil:
			case c.errType < 0 && resp.GetActivateOk() == nil:
				t.Errorf("response %v, want ActivateOK", resp)
			case c.errType >= 0 && (resp.GetActivateError() == nil || resp.GetActivateError().GetType() != c.errType):
				t.Errorf("response %v, want the error %v", resp, c.errType)
			}
			if c.call == "" && len(r.calls) > 0 || c.call != "" && (len(r.calls) != 1 || r.calls[0] != c.call) {
				t.Errorf("the router was asked %q, want %q", r.calls, c.call)
			}
		})
	}
}

func TestReboot(t *testing.T) {
	cases := []struct {
		name string
		req  *spb.RebootRequest
		err  error
		code codes.Code
		call string
	}{
		{name: "now", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD}, call: "reboot in 0s"},
		{name: "in two minutes, forced", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(2 * time.Minute), Force: true}, call: "reboot in 2m0s force"},
		{name: "the router refuses", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD}, err: status.Error(codes.FailedPrecondition, "unsaved"),
			code: codes.FailedPrecondition, call: "reboot in 0s"},
		{name: "no method", req: &spb.RebootRequest{}, code: codes.InvalidArgument},
		{name: "warm", req: &spb.RebootRequest{Method: spb.RebootMethod_WARM}, code: codes.InvalidArgument},
		{name: "part of a minute", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(90 * time.Second)}, code: codes.InvalidArgument},
		{name: "a delay past what a duration holds", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: 1 << 63}, code: codes.InvalidArgument},
		{name: "subcomponents", req: &spb.RebootRequest{Method: spb.RebootMethod_COLD, Subcomponents: []*tpb.Path{{Elem: []*tpb.PathElem{{Name: "fan"}}}}},
			code: codes.InvalidArgument},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &router{err: c.err}
			_, err := spb.NewSystemClient(serve(t, r)).Reboot(t.Context(), c.req)
			if status.Code(err) != c.code {
				t.Errorf("err = %v, want %v", err, c.code)
			}
			if c.call == "" && len(r.calls) > 0 || c.call != "" && (len(r.calls) != 1 || r.calls[0] != c.call) {
				t.Errorf("the router was asked %q, want %q", r.calls, c.call)
			}
		})
	}
}

func TestVerify(t *testing.T) {
	resp, err := ospb.NewOSClient(serve(t, &router{})).Verify(t.Context(), &ospb.VerifyRequest{})
	if err != nil || resp.GetVersion() != "v1" || resp.GetVerifyStandby().GetStandbyState().GetState() != ospb.StandbyState_UNSUPPORTED {
		t.Errorf("Verify: %v %v", resp, err)
	}
	_, err = ospb.NewOSClient(serve(t, &router{err: status.Error(codes.Unavailable, "down")})).Verify(t.Context(), &ospb.VerifyRequest{})
	if status.Code(err) != codes.Unavailable {
		t.Errorf("Verify of a router that is down: %v", err)
	}
}

func TestRebootStatus(t *testing.T) {
	at := time.Now().Add(3 * time.Minute).Truncate(time.Second)
	sub := []*tpb.Path{{Elem: []*tpb.PathElem{{Name: "fan"}}}}
	for _, c := range []struct {
		name     string
		shutdown *vyosapi.Shutdown
		err      error
		sub      []*tpb.Path
		code     codes.Code
		active   bool
		method   spb.RebootMethod
	}{
		{name: "none"},
		{name: "reboot", shutdown: &vyosapi.Shutdown{At: at}, active: true, method: spb.RebootMethod_COLD},
		{name: "poweroff", shutdown: &vyosapi.Shutdown{At: at, Poweroff: true}, active: true, method: spb.RebootMethod_POWERDOWN},
		{name: "router down", err: status.Error(codes.Unavailable, "down"), code: codes.Unavailable},
		{name: "subcomponents", sub: sub, code: codes.InvalidArgument},
	} {
		t.Run(c.name, func(t *testing.T) {
			resp, err := spb.NewSystemClient(serve(t, &router{shutdown: c.shutdown, err: c.err})).RebootStatus(t.Context(), &spb.RebootStatusRequest{Subcomponents: c.sub})
			if status.Code(err) != c.code {
				t.Fatalf("err = %v, want %v", err, c.code)
			}
			if err != nil {
				return
			}
			if resp.GetActive() != c.active || resp.GetMethod() != c.method {
				t.Errorf("active %v by %v, want %v by %v", resp.GetActive(), resp.GetMethod(), c.active, c.method)
			}
			wait := time.Duration(resp.GetWait())
			if c.active && (resp.GetWhen() != uint64(at.UnixNano()) || wait <= 2*time.Minute || wait > 3*time.Minute) {
				t.Errorf("when %d, wait %v; want %d, under 3m", resp.GetWhen(), wait, at.UnixNano())
			}
		})
	}
}

// The message of a delayed Reboot is the reason RebootStatus tells, until
// it is cancelled.
func TestCancelReboot(t *testing.T) {
	r := &router{}
	conn := serve(t, r)
	system := spb.NewSystemClient(conn)
	if _, err := system.Reboot(t.Context(), &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(5 * time.Minute), Message: "upgrade"}); err != nil {
		t.Fatal(err)
	}
	r.shutdown = &vyosapi.Shutdown{At: time.Now().Add(5 * time.Minute)}
	if resp, err := system.RebootStatus(t.Context(), &spb.RebootStatusRequest{}); err != nil || resp.GetReason() != "upgrade" {
		t.Errorf("RebootStatus: %v %v", resp, err)
	}
	if _, err := system.CancelReboot(t.Context(), &spb.CancelRebootRequest{Subcomponents: []*tpb.Path{{}}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("CancelReboot of subcomponents: %v", err)
	}
	if _, err := system.CancelReboot(t.Context(), &spb.CancelRebootRequest{Message: "not today"}); err != nil {
		t.Fatal(err)
	}
	if resp, err := system.RebootStatus(t.Context(), &spb.RebootStatusRequest{}); err != nil || resp.GetReason() != "" {
		t.Errorf("RebootStatus after the cancel: %v %v", resp, err)
	}
	if want := []string{"reboot in 5m0s", "scheduled", "cancel", "scheduled"}; !slices.Equal(r.calls, want) {
		t.Errorf("the router was asked %q, want %q", r.calls, want)
	}
	r.err = status.Error(codes.Unavailable, "down")
	if _, err := system.CancelReboot(t.Context(), &spb.CancelRebootRequest{}); status.Code(err) != codes.Unavailable {
		t.Errorf("CancelReboot of a router that is down: %v", err)
	}
}
