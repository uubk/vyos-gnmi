package gateway

import (
	"strings"
	"testing"
	"time"

	cpb "github.com/openconfig/gnoi/common"
	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

const tokenAdmin = "tok-admin-3e9a51c7"

// setPackage installs the image at path over a connection to addr that
// carries token.
func setPackage(t *testing.T, addr tlsGateway, token, path string) error {
	t.Helper()
	stream, err := spb.NewSystemClient(connect(t, addr, token)).SetPackage(t.Context())
	if err != nil {
		return err
	}
	for _, req := range []*spb.SetPackageRequest{
		{Request: &spb.SetPackageRequest_Package{Package: &spb.Package{RemoteDownload: &cpb.RemoteDownload{Protocol: cpb.RemoteDownload_HTTPS, Path: path}}}},
		{Request: &spb.SetPackageRequest_Hash{Hash: &tpb.HashType{Method: tpb.HashType_SHA256, Hash: make([]byte, 32)}}},
	} {
		if err := stream.Send(req); err != nil {
			break
		}
	}
	_, err = stream.CloseAndRecv()
	return err
}

// An admin installs and activates an image, and reboots; read-write may
// not, read-only reads the scheduled reboot, and gNOI is always served.
func TestGNOI(t *testing.T) {
	const next = "2026.12.01-0001-rolling"
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	router.SetImageURL("https://example.org/next.iso", next)
	var log testkit.Buffer
	auth := []string{"-secrets", credentialsFile(t, "token root admin "+tokenAdmin)}
	addr := servingTLS(t, router, auth, &log)

	if err := setPackage(t, addr, tokenWrite, "example.org/next.iso"); status.Code(err) != codes.PermissionDenied {
		t.Errorf("SetPackage as read-write: %v", err)
	}
	if err := setPackage(t, addr, tokenAdmin, "example.org/next.iso"); err != nil {
		t.Fatalf("SetPackage as admin: %v", err)
	}
	if names, def, _ := router.Images(); len(names) != 2 || def != vyos.Pinned().Pin.Version {
		t.Errorf("after SetPackage: images %q, booting %s next", names, def)
	}
	conn := connect(t, addr, tokenAdmin)
	resp, err := ospb.NewOSClient(conn).Activate(t.Context(), &ospb.ActivateRequest{Version: next, NoReboot: true})
	if err != nil || resp.GetActivateOk() == nil {
		t.Fatalf("Activate: %v %v", resp, err)
	}
	if _, def, _ := router.Images(); def != next || router.Reboots() != 0 {
		t.Errorf("after Activate: booting %s next, %d reboots", def, router.Reboots())
	}
	readOnly := connect(t, addr, tokenRead)
	if v, err := ospb.NewOSClient(readOnly).Verify(t.Context(), &ospb.VerifyRequest{}); err != nil || v.GetVersion() != vyos.Pinned().Pin.Version {
		t.Errorf("Verify as read-only: %v %v", v, err)
	}
	later := &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(5 * time.Minute), Message: "upgrade"}
	if _, err := spb.NewSystemClient(conn).Reboot(t.Context(), later); err != nil {
		t.Fatalf("Reboot in 5 minutes: %v", err)
	}
	if st, err := spb.NewSystemClient(readOnly).RebootStatus(t.Context(), &spb.RebootStatusRequest{}); err != nil || !st.GetActive() || st.GetReason() != "upgrade" {
		t.Errorf("RebootStatus as read-only: %v %v", st, err)
	}
	if _, err := spb.NewSystemClient(readOnly).CancelReboot(t.Context(), &spb.CancelRebootRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("CancelReboot as read-only: %v", err)
	}
	if _, err := spb.NewSystemClient(conn).CancelReboot(t.Context(), &spb.CancelRebootRequest{}); err != nil || router.ScheduledReboot() != 0 {
		t.Errorf("CancelReboot as admin: %v, scheduled in %d minutes", err, router.ScheduledReboot())
	}
	router.SetPing("192.0.2.1", "64 bytes from 192.0.2.1: icmp_seq=1 ttl=64 time=0.4 ms\n1 packets transmitted, 1 received, 0% packet loss, time 0ms\n")
	for name, c := range map[string]*grpc.ClientConn{"read-only": readOnly, "admin": conn} {
		stream, err := spb.NewSystemClient(c).Ping(t.Context(), &spb.PingRequest{Destination: "192.0.2.1", Count: 1})
		if err == nil {
			_, err = stream.Recv()
		}
		if want := map[string]codes.Code{"read-only": codes.PermissionDenied}[name]; status.Code(err) != want {
			t.Errorf("Ping as %s: %v, want %v", name, err, want)
		}
	}
	reboot := &spb.RebootRequest{Method: spb.RebootMethod_COLD}
	if _, err := spb.NewSystemClient(readOnly).Reboot(t.Context(), reboot); status.Code(err) != codes.PermissionDenied {
		t.Errorf("Reboot as read-only: %v", err)
	}
	if _, err := spb.NewSystemClient(conn).Reboot(t.Context(), reboot); err != nil || router.Reboots() != 1 {
		t.Errorf("Reboot as admin: %v, %d reboots", err, router.Reboots())
	}
	if !strings.Contains(log.String(), "by=root") {
		t.Errorf("the log does not name the caller:\n%s", log.String())
	}
}
