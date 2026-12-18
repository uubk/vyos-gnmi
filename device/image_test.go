package device_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
)

const (
	nextURL   = "https://example.org/next.iso"
	nextImage = "2026.12.01-0001-rolling"
)

func withNext(r *vyosfake.Router) { r.SetImageURL(nextURL, nextImage) }

func TestInstall(t *testing.T) {
	for _, c := range []struct {
		name, url, version string
		activate           bool
		code               codes.Code
		// def is the image the router boots next afterwards.
		def  string
		adds int
	}{
		{name: "kept", url: nextURL, def: pinnedVersion, adds: 1},
		{name: "activated", url: nextURL, activate: true, def: nextImage, adds: 1},
		{name: "named as it installs", url: nextURL, version: nextImage, def: pinnedVersion, adds: 1},
		{name: "held already", url: nextURL, version: pinnedVersion, def: pinnedVersion},
		{name: "held already, activated", url: "https://example.org/unused.iso", version: pinnedVersion, activate: true, def: pinnedVersion},
		{name: "refused", url: "https://example.org/none.iso", code: codes.FailedPrecondition, def: pinnedVersion},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := start(t, pinnedVersion, base, options(), withNext)
			r.loaded(t)
			adds := 0
			r.router.OnImage = func(string) error { adds++; return nil }
			name, err := r.dev.Install(context.Background(), c.url, c.version, c.activate)
			if code(err) != c.code {
				t.Fatalf("err = %v, want %v", err, c.code)
			}
			if _, def, _ := r.router.Images(); def != c.def || adds != c.adds {
				t.Errorf("boots %s next after %d adds, want %s after %d", def, adds, c.def, c.adds)
			}
			if want := map[bool]string{true: nextImage, false: c.version}[c.adds == 1]; err == nil && name != want {
				t.Errorf("installed as %q, want %q", name, want)
			}
		})
	}
}

// An add whose answer is lost has an outcome the gateway does not know.
func TestInstallUnanswered(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	r.router.DropImage = true
	_, err := r.dev.Install(context.Background(), nextURL, "", false)
	if code(err) != codes.Unavailable || !strings.Contains(err.Error(), "outcome is unknown") {
		t.Errorf("err = %v", err)
	}
}

func TestActivate(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	ctx := context.Background()
	if err := r.dev.Activate(ctx, nextImage, false); code(err) != codes.NotFound {
		t.Fatalf("an image the router lacks: %v", err)
	}
	if _, err := r.dev.Install(ctx, nextURL, "", false); err != nil {
		t.Fatal(err)
	}
	if err := r.dev.Activate(ctx, nextImage, true); err != nil {
		t.Fatal(err)
	}
	if _, def, running := r.router.Images(); def != nextImage || running != pinnedVersion || r.router.Reboots() != 0 {
		t.Errorf("without reboot: boots %s next, runs %s, %d reboots", def, running, r.router.Reboots())
	}
	if err := r.dev.Activate(ctx, nextImage, false); err != nil {
		t.Fatal(err)
	}
	if _, _, running := r.router.Images(); running != nextImage || r.router.Reboots() != 1 {
		t.Errorf("with reboot: runs %s after %d reboots", running, r.router.Reboots())
	}
	// The image that runs is not booted again.
	if err := r.dev.Activate(ctx, nextImage, false); err != nil || r.router.Reboots() != 1 {
		t.Errorf("the running image: %v, %d reboots", err, r.router.Reboots())
	}
}

// Nothing goes to the router while a change is unconfirmed, and no reboot
// while a change is unsaved.
func TestImageRefused(t *testing.T) {
	ctx := context.Background()
	r := start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	r.router.OnSave = func() error { return errors.New("no") }
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); code(err) != codes.Internal {
		t.Fatalf("change with a failed save: %v", err)
	}
	if _, err := r.dev.Install(ctx, nextURL, "", false); err != nil {
		t.Fatal(err)
	}
	if err := r.dev.Activate(ctx, nextImage, false); code(err) != codes.FailedPrecondition || r.router.Reboots() != 0 {
		t.Errorf("reboot with an unsaved change: %v, %d reboots", err, r.router.Reboots())
	}

	r = start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	r.router.OnConfirm = func() error { return errors.New("no") }
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); code(err) != codes.Internal {
		t.Fatalf("change with a failed confirm: %v", err)
	}
	if _, err := r.dev.Install(ctx, nextURL, "", false); code(err) != codes.FailedPrecondition {
		t.Errorf("install while a change is unconfirmed: %v", err)
	}
	if names, _, _ := r.router.Images(); slices.Contains(names, nextImage) {
		t.Error("the image was added")
	}
}

func TestReboot(t *testing.T) {
	ctx := context.Background()
	r := start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	if err := r.dev.Reboot(ctx, 3*time.Minute, false); err != nil || r.router.ScheduledReboot() != 3 || r.router.Reboots() != 0 {
		t.Errorf("in 3 minutes: %v, scheduled in %d, %d reboots", err, r.router.ScheduledReboot(), r.router.Reboots())
	}
	r.router.OnSave = func() error { return errors.New("no") }
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); code(err) != codes.Internal {
		t.Fatalf("change with a failed save: %v", err)
	}
	if err := r.dev.Reboot(ctx, 0, false); code(err) != codes.FailedPrecondition || r.router.Reboots() != 0 {
		t.Errorf("with an unsaved change: %v, %d reboots", err, r.router.Reboots())
	}
	if err := r.dev.Reboot(ctx, 0, true); err != nil || r.router.Reboots() != 1 {
		t.Errorf("forced: %v, %d reboots", err, r.router.Reboots())
	}
}

func TestRunning(t *testing.T) {
	ctx := context.Background()
	r := start(t, pinnedVersion, base, options(), withNext)
	r.loaded(t)
	if got, err := r.dev.Running(ctx); err != nil || got != pinnedVersion {
		t.Errorf("before: %q %v", got, err)
	}
	if _, err := r.dev.Install(ctx, nextURL, "", true); err != nil {
		t.Fatal(err)
	}
	if err := r.dev.Reboot(ctx, 0, false); err != nil {
		t.Fatal(err)
	}
	if got, err := r.dev.Running(ctx); err != nil || got != nextImage {
		t.Errorf("after the reboot: %q %v", got, err)
	}
}

func TestScheduledShutdown(t *testing.T) {
	for _, c := range []struct {
		name, config, shown string
		// at is when the router reboots, in UTC.
		at       string
		poweroff bool
	}{
		{name: "none", config: `{}`, shown: "Reboot or poweroff is not scheduled\n"},
		{name: "UTC", config: `{}`, shown: "Reboot is scheduled 2026-12-01 13:00:00\n", at: "2026-12-01 13:00:00"},
		{name: "in the router's time zone", config: `{"system":{"time-zone":"Asia/Kolkata"}}`, shown: "Reboot is scheduled 2026-12-01 13:00:00\n", at: "2026-12-01 07:30:00"},
		{name: "poweroff", config: `{}`, shown: "Poweroff is scheduled 2026-12-01 13:00:00\n", at: "2026-12-01 13:00:00", poweroff: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := start(t, pinnedVersion, c.config, options(), func(r *vyosfake.Router) { r.SetShow("reboot", c.shown) })
			r.loaded(t)
			s, err := r.dev.ScheduledShutdown(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if c.at == "" {
				if s != nil {
					t.Errorf("scheduled %+v, want none", s)
				}
				return
			}
			if s == nil || s.At.UTC().Format(time.DateTime) != c.at || s.Poweroff != c.poweroff {
				t.Errorf("scheduled %+v, want at %s, poweroff %v", s, c.at, c.poweroff)
			}
		})
	}
}

func TestCancelReboot(t *testing.T) {
	ctx := context.Background()
	r := start(t, pinnedVersion, `{}`, options(), nil)
	r.loaded(t)
	if err := r.dev.Reboot(ctx, 5*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	s, err := r.dev.ScheduledShutdown(ctx)
	if err != nil || s == nil || time.Until(s.At) <= 4*time.Minute || time.Until(s.At) > 5*time.Minute {
		t.Fatalf("scheduled after the reboot in 5 minutes: %+v %v", s, err)
	}
	if err := r.dev.CancelReboot(ctx); err != nil {
		t.Fatal(err)
	}
	if s, err := r.dev.ScheduledShutdown(ctx); err != nil || s != nil || r.router.Reboots() != 0 {
		t.Errorf("scheduled after the cancel: %+v %v, %d reboots", s, err, r.router.Reboots())
	}
}
