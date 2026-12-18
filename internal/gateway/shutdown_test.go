package gateway

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/device"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// newTracked is a tracked device of a fake router, without guard.
func newTracked(t *testing.T) (*tracked, *vyosfake.Router) {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	api := vyosapi.New(router.URL, router.Key, router.Client())
	return track(device.New(api, vyos.Pinned(), device.Options{}, slog.New(slog.DiscardHandler)), nil), router
}

// hostName is an edit that sets the host name.
func hostName(t *testing.T, name string) func(*data.Node) (*data.Node, error) {
	return func(*data.Node) (*data.Node, error) {
		tree, _, err := native.FromVyOS(vyos.Pinned().Root, []byte(`{"system":{"host-name":"`+name+`","config-management":{"commit-confirm":{"action":"reload"}}}}`))
		if err != nil {
			t.Error(err)
		}
		return tree, err
	}
}

func TestShutdownRefusesChanges(t *testing.T) {
	dev, router := newTracked(t)
	inFlight := make(chan struct{}, 1)
	release := make(chan struct{})
	router.OnConfigure = func([]native.Command, int) error {
		inFlight <- struct{}{}
		<-release
		return nil
	}
	ctx := context.Background()
	held := make(chan error, 1)
	go func() {
		_, err := dev.Change(ctx, hostName(t, "a"))
		held <- err
	}()
	<-inFlight

	dev.refuse(errStopping)
	drained := make(chan struct{})
	go func() {
		dev.drain(errStopping)
		close(drained)
	}()
	// Behind the change in flight: refused at once, not queued.
	waiting, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := dev.Change(waiting, hostName(t, "b")); status.Code(err) != codes.Unavailable {
		t.Errorf("a change during shutdown: %v, want Unavailable", err)
	}
	select {
	case <-drained:
		t.Fatal("the wait ended with a change in flight")
	default:
	}

	close(release)
	if err := <-held; err != nil {
		t.Errorf("the change in flight: %v", err)
	}
	select {
	case <-drained:
	case <-time.After(3 * time.Second):
		t.Fatal("the wait did not end after the change")
	}
	if _, err := dev.Change(ctx, hostName(t, "c")); status.Code(err) != codes.Unavailable {
		t.Errorf("a change after shutdown: %v, want Unavailable", err)
	}
	if n := router.Configures(); n != 1 {
		t.Errorf("%d changes reached the router, want the one in flight", n)
	}
}

// A change admitted before the shutdown that still waits for its turn has
// sent nothing: it is refused when the shutdown begins.
func TestShutdownRefusesQueuedChange(t *testing.T) {
	dev, router := newTracked(t)
	inFlight := make(chan struct{}, 2)
	release := make(chan struct{})
	router.OnConfigure = func([]native.Command, int) error {
		inFlight <- struct{}{}
		<-release
		return nil
	}
	ctx := context.Background()
	held := make(chan error, 1)
	go func() {
		_, err := dev.Change(ctx, hostName(t, "a"))
		held <- err
	}()
	<-inFlight
	queued := make(chan error, 1)
	b := &admittedContext{Context: ctx, admitted: make(chan struct{})}
	go func() {
		_, err := dev.Change(b, hostName(t, "b"))
		queued <- err
	}()
	// The second change is admitted, and waits for the turn the first one
	// holds.
	<-b.admitted
	dev.refuse(errStopping)
	close(release)
	if err := <-held; err != nil {
		t.Errorf("the change in flight: %v", err)
	}
	if err := <-queued; status.Code(err) != codes.Unavailable {
		t.Errorf("the queued change: %v, want Unavailable", err)
	}
	dev.drain(errStopping)
	if n := router.Configures(); n != 1 {
		t.Errorf("%d changes reached the router, want the one in flight", n)
	}
}

// admittedContext closes admitted when its Done is first called: a change
// asks for it once it is admitted.
type admittedContext struct {
	context.Context
	once     sync.Once
	admitted chan struct{}
}

func (c *admittedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.admitted) })
	return c.Context.Done()
}

// TestShutdownRace runs changes beside the shutdown, some begun before it
// and some after: none reaches the router once the wait for changes in
// flight is over. Run it with -race.
func TestShutdownRace(t *testing.T) {
	dev, router := newTracked(t)
	var over atomic.Bool
	first := make(chan struct{})
	var once sync.Once
	router.OnConfigure = func([]native.Command, int) error {
		if over.Load() {
			t.Error("a change reached the router after the wait for changes in flight")
		}
		once.Do(func() { close(first) })
		return nil
	}
	var changes sync.WaitGroup
	wave := func(from int, start <-chan struct{}) {
		for i := from; i < from+10; i++ {
			changes.Go(func() {
				<-start
				_, err := dev.Change(context.Background(), hostName(t, "r"+strconv.Itoa(i)))
				if code := status.Code(err); code != codes.OK && code != codes.Unavailable {
					t.Errorf("change %d: %v", i, err)
				}
			})
		}
	}
	before, after := make(chan struct{}), make(chan struct{})
	wave(0, before)
	wave(10, after)
	close(before)
	<-first
	dev.refuse(errStopping)
	close(after)
	dev.drain(errStopping)
	over.Store(true)
	changes.Wait()
}
