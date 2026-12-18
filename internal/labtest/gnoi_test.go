package labtest

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	cpb "github.com/openconfig/gnoi/common"
	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"

	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	// envImageURL is the HTTP or HTTPS URL of an ISO image the lab router
	// does not hold.
	envImageURL = "VYOS_LAB_IMAGE_URL"
	// envReboot lets the tests reboot the lab router.
	envReboot = "VYOS_LAB_REBOOT"
	// rebootDelay is the delay of the reboot that is cancelled.
	rebootDelay = 10 * time.Minute
	// bootTime bounds the wait for the router to boot.
	bootTime = 10 * time.Minute
)

// images returns the images of the lab router, and the ones it runs and
// boots next.
func (l *lab) images(t *testing.T) (images []vyosapi.Image, running, def string) {
	t.Helper()
	images, err := l.api.Images(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range images {
		if im.Running {
			running = im.Name
		}
		if im.Default {
			def = im.Name
		}
	}
	return images, running, def
}

func (l *lab) verify(t *testing.T) string {
	t.Helper()
	resp, err := ospb.NewOSClient(l.conn).Verify(t.Context(), &ospb.VerifyRequest{})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return resp.GetVersion()
}

func (l *lab) activate(t *testing.T, name string, noReboot bool) (*ospb.ActivateResponse, error) {
	t.Helper()
	return ospb.NewOSClient(l.conn).Activate(t.Context(), &ospb.ActivateRequest{Version: name, NoReboot: noReboot})
}

// A reboot in 10 minutes is told by RebootStatus, in the router's time
// zone, and cancelled.
func TestLabRebootCancelled(t *testing.T) {
	l := start(t)
	system := spb.NewSystemClient(l.conn)
	if _, running, _ := l.images(t); l.verify(t) != running {
		t.Errorf("Verify does not tell %q, which the router runs", running)
	}
	t.Cleanup(func() {
		if err := l.api.CancelReboot(context.Background()); err != nil {
			t.Errorf("THE LAB ROUTER MAY REBOOT: %v", err)
		}
	})
	asked := time.Now()
	if _, err := system.Reboot(t.Context(), &spb.RebootRequest{Method: spb.RebootMethod_COLD, Delay: uint64(rebootDelay), Message: "lab test"}); err != nil {
		t.Fatalf("Reboot in %v: %v", rebootDelay, err)
	}
	st, err := system.RebootStatus(t.Context(), &spb.RebootStatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// The router tells the time to the second, and may round the delay to
	// the minute.
	when := time.Unix(0, int64(st.GetWhen()))
	if due := asked.Add(rebootDelay); !st.GetActive() || st.GetReason() != "lab test" || st.GetMethod() != spb.RebootMethod_COLD ||
		when.Before(due.Add(-time.Minute)) || when.After(due.Add(time.Minute)) {
		t.Errorf("RebootStatus: %v, due at %v (when %v)", st, due, when)
	}
	if _, err := system.CancelReboot(t.Context(), &spb.CancelRebootRequest{Message: "lab test"}); err != nil {
		t.Fatalf("CancelReboot: %v", err)
	}
	if st, err := system.RebootStatus(t.Context(), &spb.RebootStatusRequest{}); err != nil || st.GetActive() {
		t.Errorf("RebootStatus after the cancel: %v %v", st, err)
	}
	if s, err := l.api.ScheduledShutdown(t.Context(), time.UTC); err != nil || s != nil {
		t.Errorf("the router has scheduled %+v %v", s, err)
	}
}

// SetPackage installs the image at VYOS_LAB_IMAGE_URL without changing the
// image the router boots next, Activate keeps that one, then makes the new
// image the one and back. With
// VYOS_LAB_REBOOT the router boots it and back. The image is deleted.
func TestLabSetPackage(t *testing.T) {
	url := os.Getenv(envImageURL)
	if url == "" {
		t.Skipf("%s is not set", envImageURL)
	}
	protocol := cpb.RemoteDownload_HTTPS
	if strings.HasPrefix(url, "http://") {
		protocol = cpb.RemoteDownload_HTTP
	}
	l := start(t)
	before, running, def := l.images(t)
	stream, err := spb.NewSystemClient(l.conn).SetPackage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []*spb.SetPackageRequest{
		{Request: &spb.SetPackageRequest_Package{Package: &spb.Package{RemoteDownload: &cpb.RemoteDownload{Protocol: protocol, Path: url}}}},
		{Request: &spb.SetPackageRequest_Hash{Hash: &tpb.HashType{Method: tpb.HashType_SHA256, Hash: make([]byte, 32)}}},
	} {
		if err := stream.Send(req); err != nil {
			break
		}
	}
	installing := time.Now()
	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatalf("SetPackage: %v", err)
	}
	after, _, afterDef := l.images(t)
	var added string
	for _, im := range after {
		if !slices.ContainsFunc(before, func(b vyosapi.Image) bool { return b.Name == im.Name }) {
			added = im.Name
		}
	}
	t.Logf("installed %s in %v", added, time.Since(installing).Round(time.Second))
	if added == "" {
		t.Fatal("the router holds no new image")
	}
	t.Cleanup(func() {
		ctx := context.Background()
		// The router refuses to set the image it boots next already.
		images, err := l.api.Images(ctx)
		if i := slices.IndexFunc(images, func(im vyosapi.Image) bool { return im.Default }); err != nil || i < 0 || images[i].Name != def {
			if err := l.api.SetDefaultImage(ctx, def); err != nil {
				t.Errorf("the lab router may boot %s next: %v", added, err)
			}
		}
		if err := l.api.DeleteImage(ctx, added); err != nil {
			t.Errorf("the lab router holds %s: %v", added, err)
		}
	})
	if afterDef != def {
		t.Errorf("boots %s next, want %s as before", afterDef, def)
	}
	if resp, err := l.activate(t, "no-such-image", true); err != nil || resp.GetActivateError().GetType() != ospb.ActivateError_NON_EXISTENT_VERSION {
		t.Errorf("Activate of no image: %v %v", resp, err)
	}
	// def first, which the router boots next already.
	for _, name := range []string{def, added, def} {
		if resp, err := l.activate(t, name, true); err != nil || resp.GetActivateOk() == nil {
			t.Fatalf("Activate %s without reboot: %v %v", name, resp, err)
		}
		if _, _, now := l.images(t); now != name {
			t.Errorf("after Activate %s: boots %s next", name, now)
		}
	}
	if os.Getenv(envReboot) == "" {
		t.Logf("%s is not set: the router is not rebooted", envReboot)
		return
	}
	for _, name := range []string{added, running} {
		booted(t, l, name)
	}
}

// booted activates the image of the name with a reboot and waits until the
// router runs it.
func booted(t *testing.T, l *lab, name string) {
	t.Helper()
	if resp, err := l.activate(t, name, false); err != nil || resp.GetActivateOk() == nil {
		t.Fatalf("Activate %s: %v %v", name, resp, err)
	}
	rebooting := time.Now()
	testkit.Within(t, bootTime, "the router to run "+name, func() bool {
		time.Sleep(5 * time.Second)
		resp, err := ospb.NewOSClient(l.conn).Verify(t.Context(), &ospb.VerifyRequest{})
		return err == nil && resp.GetVersion() == name
	})
	t.Logf("runs %s after %v", name, time.Since(rebooting).Round(time.Second))
}

// Ping and Traceroute of the router's own loopback, which answers on any
// router.
func TestLabProbes(t *testing.T) {
	l := start(t)
	system := spb.NewSystemClient(l.conn)
	ping, err := system.Ping(t.Context(), &spb.PingRequest{Destination: "127.0.0.1", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	var pinged []*spb.PingResponse
	for {
		r, err := ping.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Ping: %v", err)
		}
		pinged = append(pinged, r)
	}
	if n := len(pinged); n != 3 || pinged[0].GetSource() != "127.0.0.1" || pinged[0].GetTime() <= 0 ||
		pinged[n-1].GetSent() != 2 || pinged[n-1].GetReceived() != 2 || pinged[n-1].GetAvgTime() <= 0 {
		t.Errorf("Ping: %v", pinged)
	}
	trace, err := system.Traceroute(t.Context(), &spb.TracerouteRequest{Destination: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	var traced []*spb.TracerouteResponse
	for {
		r, err := trace.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Traceroute: %v", err)
		}
		traced = append(traced, r)
	}
	if len(traced) != 2 || traced[0].GetDestinationAddress() != "127.0.0.1" ||
		traced[1].GetHop() != 1 || traced[1].GetState() != spb.TracerouteResponse_DEFAULT || traced[1].GetAddress()+traced[1].GetName() == "" {
		t.Errorf("Traceroute: %v", traced)
	}
	t.Logf("Ping: %v\nTraceroute: %v", pinged, traced)
}
