// Package gnoi serves the gNOI services System and OS, each call for the
// router it is for:
// SetPackage installs a system image that the router downloads, Activate
// makes an image the one the router boots and reboots it, Reboot reboots
// it, RebootStatus tells the reboot scheduled and CancelReboot cancels it,
// Ping and Traceroute probe from the router, and Verify tells the image it
// runs. The other methods are not implemented.
package gnoi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	cpb "github.com/openconfig/gnoi/common"
	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	kit "github.com/uubk/gnxi-kit/v2/gnoi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// Router installs and activates the system images of the router. Errors
// carry a gRPC status.
type Router interface {
	// Install has the router download the image at url and install it,
	// and returns its name.
	Install(ctx context.Context, url, version string, activate bool) (string, error)
	// Activate makes the router boot the image next, and reboots it
	// unless noReboot. NotFound says that the router holds no such image.
	Activate(ctx context.Context, name string, noReboot bool) error
	// Reboot reboots the router after delay, whole minutes; force reboots
	// although a change holds whose save failed.
	Reboot(ctx context.Context, delay time.Duration, force bool) error
	// ScheduledShutdown returns the reboot or poweroff the router has
	// scheduled, nil for none.
	ScheduledShutdown(ctx context.Context) (*vyosapi.Shutdown, error)
	// CancelReboot cancels it.
	CancelReboot(ctx context.Context) error
	// Running returns the name of the image the router runs.
	Running(ctx context.Context) (string, error)
	// Ping pings host count times, in vrf unless it is empty.
	Ping(ctx context.Context, host string, count int, vrf string) (*vyosapi.Pinged, error)
	// Traceroute traces the route to host, in vrf unless it is empty.
	Traceroute(ctx context.Context, host, vrf string) (*vyosapi.Traced, error)
}

type backend struct {
	name   string
	router Router
	log    *slog.Logger
	mu     sync.Mutex
	reason string
}

func New(name string, router Router, log *slog.Logger) kit.Backend {
	b := &backend{name: name, router: router, log: log}
	return kit.Backend{System: &system{s: b}, OS: &software{s: b}}
}

// Roles states the role each method needs. Verify and RebootStatus read;
// Ping and Traceroute send packets from the router and need
// auth.ReadWrite; what replaces the
// router's software or reboots it needs auth.Admin, and so do the methods
// that are not implemented, so that only a caller who may use the service
// learns that.
func Roles() map[string]auth.Role {
	roles := kit.Roles()
	for m := range roles {
		if !registered(m) {
			delete(roles, m)
		}
	}
	roles[spb.System_Ping_FullMethodName] = auth.ReadWrite
	roles[spb.System_Traceroute_FullMethodName] = auth.ReadWrite
	for _, m := range []string{spb.System_Time_FullMethodName, spb.System_SwitchControlProcessor_FullMethodName, spb.System_KillProcess_FullMethodName} {
		roles[m] = auth.Admin
	}
	return roles
}

// Targeted names the methods whose calls are for a router; each resolves
// it with Routers first.
func Targeted() []string {
	methods := slices.DeleteFunc(kit.Targeted(), func(m string) bool {
		return !registered(m) || m == spb.System_Time_FullMethodName || m == ospb.OS_Install_FullMethodName
	})
	return append(methods, spb.System_Ping_FullMethodName, spb.System_Traceroute_FullMethodName)
}

func registered(m string) bool {
	return strings.HasPrefix(m, "/"+spb.System_ServiceDesc.ServiceName+"/") || strings.HasPrefix(m, "/"+ospb.OS_ServiceDesc.ServiceName+"/")
}

// caller names who calls, for the log.
func caller(ctx context.Context) string {
	id, _ := auth.FromContext(ctx)
	return id.Name
}

type system struct {
	spb.UnimplementedSystemServer
	s *backend
}

// SetPackage takes a package with a remote_download of HTTP or HTTPS, then
// its hash, and has the router download and install the image. The
// router's API takes no credentials, source address or VRF for the
// download, and the hash is not checked: the router downloads the file the
// gateway never sees. The router checks the image's own checksums, and its
// signature when the URL with ".minisig" has one.
func (y *system) SetPackage(stream spb.System_SetPackageServer) error {
	ctx := stream.Context()
	target, router := y.s.name, y.s.router
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	pkg := first.GetPackage()
	if pkg == nil {
		return status.Error(codes.InvalidArgument, "a SetPackage starts with a package")
	}
	src, err := downloadURL(pkg.GetRemoteDownload())
	if err != nil {
		return err
	}
	for hashed := false; !hashed; {
		req, err := stream.Recv()
		switch {
		case errors.Is(err, io.EOF):
			return status.Error(codes.InvalidArgument, "the package ends without its hash: it is incomplete")
		case err != nil:
			return err
		case req.GetContents() != nil:
			return status.Error(codes.InvalidArgument, "a package with a remote_download has no contents")
		case req.GetHash() != nil:
			hashed = true
		}
	}
	y.s.log.Info("installing a system image on request", "target", target, "url", src, "version", pkg.GetVersion(), "activate", pkg.GetActivate(), "by", caller(ctx))
	name, err := router.Install(ctx, src, pkg.GetVersion(), pkg.GetActivate())
	if err != nil {
		return err
	}
	y.s.log.Info("system image installed on request", "target", target, "name", name, "activate", pkg.GetActivate(), "by", caller(ctx))
	return stream.SendAndClose(&spb.SetPackageResponse{})
}

// Reboot reboots the router: COLD, the one method it has, now or after a
// delay of whole minutes. A router that holds a change whose save failed is
// rebooted only with force.
func (y *system) Reboot(ctx context.Context, req *spb.RebootRequest) (*spb.RebootResponse, error) {
	target, router := y.s.name, y.s.router
	switch {
	case req.GetMethod() != spb.RebootMethod_COLD:
		return nil, status.Errorf(codes.InvalidArgument, "the method %v is not one the router has: it reboots, which is COLD", req.GetMethod())
	case len(req.GetSubcomponents()) > 0:
		return nil, errSubcomponents
	case req.GetDelay()%uint64(time.Minute) != 0 || req.GetDelay()/uint64(time.Minute) > math.MaxInt32:
		return nil, status.Error(codes.InvalidArgument, "the router takes a delay of whole minutes")
	}
	delay := time.Duration(req.GetDelay()/uint64(time.Minute)) * time.Minute //nolint:gosec // at most MaxInt32 minutes, checked above
	y.s.log.Info("rebooting the router on request", "target", target, "in", delay, "force", req.GetForce(), "message", req.GetMessage(), "by", caller(ctx))
	if err := router.Reboot(ctx, delay, req.GetForce()); err != nil {
		return nil, err
	}
	y.s.setReason(req.GetMessage())
	return &spb.RebootResponse{}, nil
}

// RebootStatus tells the reboot the router has scheduled, or its poweroff
// as POWERDOWN, with the message of the Reboot that scheduled it. Count
// and the outcome of the last reboot stay empty: the router tells
// neither.
func (y *system) RebootStatus(ctx context.Context, req *spb.RebootStatusRequest) (*spb.RebootStatusResponse, error) {
	router := y.s.router
	if len(req.GetSubcomponents()) > 0 {
		return nil, errSubcomponents
	}
	s, err := router.ScheduledShutdown(ctx)
	switch {
	case err != nil:
		return nil, err
	case s == nil:
		return &spb.RebootStatusResponse{}, nil
	}
	resp := &spb.RebootStatusResponse{Active: true, Method: spb.RebootMethod_COLD, Reason: y.s.getReason()}
	if s.Poweroff {
		resp.Method = spb.RebootMethod_POWERDOWN
	}
	resp.When = uint64(s.At.UnixNano())
	resp.Wait = uint64(max(time.Until(s.At), 0).Nanoseconds()) //nolint:gosec // not negative
	return resp, nil
}

// CancelReboot cancels the reboot or poweroff the router has scheduled.
// Its message is logged.
func (y *system) CancelReboot(ctx context.Context, req *spb.CancelRebootRequest) (*spb.CancelRebootResponse, error) {
	target, router := y.s.name, y.s.router
	if len(req.GetSubcomponents()) > 0 {
		return nil, errSubcomponents
	}
	y.s.log.Info("cancelling the reboot on request", "target", target, "message", req.GetMessage(), "by", caller(ctx))
	if err := router.CancelReboot(ctx); err != nil {
		return nil, err
	}
	y.s.setReason("")
	return &spb.CancelRebootResponse{}, nil
}

var errSubcomponents = status.Error(codes.InvalidArgument, "the router is rebooted as a whole: subcomponents are not supported")

func (s *backend) setReason(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reason = reason
}

func (s *backend) getReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}

// schemes are the URL schemes of the protocols the router downloads with.
var schemes = map[cpb.RemoteDownload_Protocol]string{
	cpb.RemoteDownload_HTTP:  "http",
	cpb.RemoteDownload_HTTPS: "https",
}

// downloadURL is the URL the router downloads the image of d from. Its
// path is a URL, or one without its scheme as gNOI writes it.
func downloadURL(d *cpb.RemoteDownload) (string, error) {
	if d == nil {
		return "", status.Error(codes.Unimplemented, "the router downloads an image itself: give a remote_download with an HTTP or HTTPS URL")
	}
	scheme, ok := schemes[d.GetProtocol()]
	switch {
	case !ok:
		return "", status.Errorf(codes.Unimplemented, "the router is given a URL of HTTP or HTTPS, not of %v", d.GetProtocol())
	case d.GetCredentials() != nil || d.GetSourceAddress() != "" || d.GetSourceVrf() != "":
		return "", status.Error(codes.Unimplemented, "the router's API takes no credentials, source address or VRF for the download")
	}
	raw := d.GetPath()
	if !strings.Contains(raw, "://") {
		raw = scheme + "://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != scheme || u.Host == "" {
		return "", status.Errorf(codes.InvalidArgument, "the path %q is no %s URL", d.GetPath(), scheme)
	}
	return u.String(), nil
}

type software struct {
	ospb.UnimplementedOSServer
	s *backend
}

// Activate makes the router boot the version, the name of one of its
// images, and reboots it unless no_reboot.
func (o *software) Activate(ctx context.Context, req *ospb.ActivateRequest) (*ospb.ActivateResponse, error) {
	target, router := o.s.name, o.s.router
	refuse := func(kind ospb.ActivateError_Type, detail string) (*ospb.ActivateResponse, error) {
		return &ospb.ActivateResponse{Response: &ospb.ActivateResponse_ActivateError{ActivateError: &ospb.ActivateError{Type: kind, Detail: detail}}}, nil
	}
	switch {
	case req.GetStandbySupervisor():
		return refuse(ospb.ActivateError_NOT_SUPPORTED_ON_BACKUP, "the router has no standby supervisor")
	case req.GetVersion() == "":
		return refuse(ospb.ActivateError_NON_EXISTENT_VERSION, "no version is given")
	case req.GetBootConfig() != nil:
		return nil, status.Error(codes.Unimplemented, "a boot configuration is not supported")
	}
	o.s.log.Info("activating a system image on request", "target", target, "name", req.GetVersion(), "reboot", !req.GetNoReboot(), "by", caller(ctx))
	err := router.Activate(ctx, req.GetVersion(), req.GetNoReboot())
	if status.Code(err) == codes.NotFound {
		return refuse(ospb.ActivateError_NON_EXISTENT_VERSION, status.Convert(err).Message())
	}
	if err != nil {
		return nil, err
	}
	return &ospb.ActivateResponse{Response: &ospb.ActivateResponse_ActivateOk{ActivateOk: &ospb.ActivateOK{}}}, nil
}

// Verify tells the name of the image the router runs, which is its version
// unless it was named otherwise when installed. activation_fail_message
// stays empty: the router tells of no image it fell back from.
func (o *software) Verify(ctx context.Context, _ *ospb.VerifyRequest) (*ospb.VerifyResponse, error) {
	router := o.s.router
	running, err := router.Running(ctx)
	if err != nil {
		return nil, err
	}
	return &ospb.VerifyResponse{
		Version: running,
		VerifyStandby: &ospb.VerifyStandby{State: &ospb.VerifyStandby_StandbyState{
			StandbyState: &ospb.StandbyState{State: ospb.StandbyState_UNSUPPORTED},
		}},
	}, nil
}
