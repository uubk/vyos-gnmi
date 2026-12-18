package device_test

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/testkit"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/device"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	reread = 20 * time.Millisecond
	// reload is a router configuration whose commit-confirm reverts by reload.
	reload = `"system":{"config-management":{"commit-confirm":{"action":"reload"}}}`
)

var pinnedVersion = vyos.Pinned().Pin.Version

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// warnings counts the WARN records of the log that contain all of the texts.
func warnings(log *testkit.Buffer, texts ...string) int {
	count := 0
lines:
	for _, line := range strings.Split(log.String(), "\n") {
		if !strings.Contains(line, "level=WARN") {
			continue
		}
		for _, text := range texts {
			if !strings.Contains(line, text) {
				continue lines
			}
		}
		count++
	}
	return count
}

type rig struct {
	router *vyosfake.Router
	dev    *device.Device
	clock  *clock
	logs   *testkit.Buffer
	cut    *cutoff
}

// cutoff sends a request to the router, or, when its path is cut, to a
// transport whose dial is refused.
type cutoff struct {
	router, refusing http.RoundTripper

	mu       sync.Mutex
	paths    map[string]bool
	refusals int
}

func newCutoff(router http.RoundTripper) *cutoff {
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	return &cutoff{router: router, refusing: &http.Transport{DialContext: refuse}, paths: map[string]bool{}}
}

// set cuts the path, or joins it again.
func (c *cutoff) set(path string, cut bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paths[path] = cut
}

// refused is the number of requests whose dial was refused.
func (c *cutoff) refused() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refusals
}

func (c *cutoff) RoundTrip(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	cut := c.paths[req.URL.Path]
	if cut {
		c.refusals++
	}
	c.mu.Unlock()
	if cut {
		return c.refusing.RoundTrip(req)
	}
	return c.router.RoundTrip(req)
}

func options() device.Options {
	return device.Options{Reread: reread, Retry: 5 * time.Millisecond, Guard: 1, Save: true, ChangeTimeout: 300 * time.Millisecond}
}

// start runs a device against a fake router that holds config.
func start(t *testing.T, version, config string, o device.Options, prepare func(*vyosfake.Router)) *rig {
	t.Helper()
	r := &rig{router: vyosfake.New(t, version, config), clock: &clock{t: time.Unix(1_800_000_000, 0)}, logs: &testkit.Buffer{}}
	if prepare != nil {
		prepare(r.router)
	}
	o.Now = r.clock.Now
	r.cut = newCutoff(r.router.Client().Transport)
	api := vyosapi.New(r.router.URL, r.router.Key, &http.Client{Transport: r.cut})
	r.dev = device.New(api, vyos.Pinned(), o, slog.New(slog.NewTextHandler(r.logs, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.dev.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func current(d *device.Device) string {
	snap, _ := d.Current()
	if snap == nil {
		return ""
	}
	return string(data.RootJSON(snap.Tree, false))
}

func (r *rig) loaded(t *testing.T) {
	t.Helper()
	testkit.Eventually(t, "the first read", func() bool { return current(r.dev) != "" })
}

func TestRead(t *testing.T) {
	router := vyosfake.New(t, pinnedVersion, `{"system":{"host-name":"a"}}`)
	api := vyosapi.New(router.URL, router.Key, router.Client())
	dev := device.New(api, vyos.Pinned(), options(), slog.New(slog.DiscardHandler))
	snap, changed := dev.Current()
	if snap != nil {
		t.Fatal("a snapshot before the first read")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); dev.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("the first read did not close the channel")
	}
	if got := current(dev); got != `{"vyos":{"system":{"host-name":"a"}}}` {
		t.Errorf("first read = %s", got)
	}
	router.SetConfig(`{"system":{"host-name":"b"}}`)
	testkit.Eventually(t, "the change by someone else", func() bool { return current(dev) == `{"vyos":{"system":{"host-name":"b"}}}` })
	_, c1 := dev.Current()
	select {
	case <-c1:
	case <-time.After(3 * time.Second):
		t.Fatal("an unchanged read did not close the channel")
	}
}

func TestVersionWarning(t *testing.T) {
	r := start(t, "2026.12.01-0020-rolling", `{}`, options(), nil)
	r.loaded(t)
	testkit.Eventually(t, "the warning", func() bool { return warnings(r.logs, "2026.12.01-0020-rolling", pinnedVersion) == 1 })
	time.Sleep(5 * reread)
	if n := warnings(r.logs, "2026.12.01-0020-rolling"); n != 1 {
		t.Errorf("%d version warnings, want 1", n)
	}
	same := start(t, pinnedVersion, `{}`, options(), nil)
	same.loaded(t)
	time.Sleep(3 * reread)
	if n := warnings(same.logs, pinnedVersion); n != 0 {
		t.Errorf("%d warnings for the pinned version:\n%s", n, same.logs.String())
	}
}

func TestUnknownLogged(t *testing.T) {
	r := start(t, pinnedVersion, `{"newthing":{"a":"b"},"system":{"host-name":"a"}}`, options(), nil)
	r.loaded(t)
	if got := current(r.dev); got != `{"vyos":{"system":{"host-name":"a"}}}` {
		t.Errorf("served = %s", got)
	}
	time.Sleep(5 * reread)
	if n := warnings(r.logs, "newthing"); n != 1 {
		t.Errorf("%d warnings for the unknown path, want 1:\n%s", n, r.logs.String())
	}
}

func TestDownAtStart(t *testing.T) {
	r := start(t, pinnedVersion, `{}`, options(), func(r *vyosfake.Router) { r.SetDown(true) })
	testkit.Eventually(t, "a warning about the read", func() bool { return warnings(r.logs, "read") >= 1 })
	if current(r.dev) != "" {
		t.Error("a snapshot of a router that is down")
	}
	time.Sleep(5 * reread)
	if n := warnings(r.logs, "read"); n != 1 {
		t.Errorf("%d warnings for one cause, want 1:\n%s", n, r.logs.String())
	}
	r.router.SetDown(false)
	r.loaded(t)
}

func TestWrongKey(t *testing.T) {
	router := vyosfake.New(t, pinnedVersion, `{}`)
	logs := &testkit.Buffer{}
	dev := device.New(vyosapi.New(router.URL, "wrong", router.Client()), vyos.Pinned(), options(), slog.New(slog.NewTextHandler(logs, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); dev.Run(ctx) }()
	defer func() { cancel(); <-done }()
	testkit.Eventually(t, "the warning", func() bool { return warnings(logs, "API key refused") == 1 })
	if strings.Contains(logs.String(), "wrong") {
		t.Errorf("the key is in the log:\n%s", logs.String())
	}
}

func TestWithdraw(t *testing.T) {
	r := start(t, pinnedVersion, `{"system":{"host-name":"a"}}`, options(), nil)
	r.loaded(t)
	r.router.SetDown(true)
	time.Sleep(5 * reread)
	if current(r.dev) == "" {
		t.Fatal("withdrawn although it is not older than three rereads")
	}
	r.clock.Advance(3*reread + time.Millisecond)
	testkit.Eventually(t, "the withdrawal", func() bool { return current(r.dev) == "" })
	r.router.SetDown(false)
	r.loaded(t)
}

func TestPeriodicReadFailures(t *testing.T) {
	r := start(t, pinnedVersion, `{}`, options(), func(r *vyosfake.Router) { r.SetDown(true) })
	testkit.Eventually(t, "a failed periodic read", func() bool { return r.dev.Status().ReadFailures > 0 })
}

func TestSetReadFailureIsNotPeriodic(t *testing.T) {
	router := vyosfake.New(t, pinnedVersion, `{}`)
	router.SetDown(true)
	dev := device.New(vyosapi.New(router.URL, router.Key, router.Client()), vyos.Pinned(), options(), slog.New(slog.DiscardHandler))
	_, err := dev.Change(context.Background(), func(tree *data.Node) (*data.Node, error) { return tree, nil })
	if err == nil {
		t.Fatal("a Set read that fails")
	}
	if got := dev.Status().ReadFailures; got != 0 {
		t.Errorf("periodic read failures = %d, want 0", got)
	}
}
