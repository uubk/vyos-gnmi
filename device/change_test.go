package device_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/testkit"
	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

const base = `{` + reload + `}`

// describe is an edit that sets the description of a dummy interface.
func describe(name, text string) func(*data.Node) (*data.Node, error) {
	return func(tree *data.Node) (*data.Node, error) {
		p, err := data.Resolve(vyos.Pinned().Root, []data.Elem{
			{Name: "vyos"}, {Name: "interfaces"}, {Name: "dummy", Keys: map[string]string{"name": name}}, {Name: "description"},
		})
		if err != nil {
			return nil, err
		}
		v, err := data.ParseScalar(p, text)
		if err != nil {
			return nil, err
		}
		return data.Update(tree, p, v)
	}
}

func code(err error) codes.Code { return status.Code(err) }

func TestChange(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	snap, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"vyos":{"interfaces":{"dummy":[{"name":"dum0","description":"x"}]},"system":{"config-management":{"commit-confirm":{"action":"reload"}}}}}`
	if got := string(data.RootJSON(snap.Tree, false)); got != want {
		t.Errorf("returned %s", got)
	}
	if got := current(r.dev); got != want {
		t.Errorf("served %s", got)
	}
	if !strings.Contains(r.router.Config(), `"dum0":{"description":"x"}`) {
		t.Errorf("router holds %s", r.router.Config())
	}
	if r.router.Pending() || r.router.ConfirmMinutes() != 1 || r.router.Saved() != 1 {
		t.Errorf("pending %v, confirm minutes %d, saved %d", r.router.Pending(), r.router.ConfirmMinutes(), r.router.Saved())
	}
	if !snap.Time.Equal(r.clock.Now()) {
		t.Errorf("snapshot time %v", snap.Time)
	}
}

func TestChangeNothing(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	snap, err := r.dev.Change(context.Background(), func(tree *data.Node) (*data.Node, error) { return tree, nil })
	if err != nil || snap == nil {
		t.Fatalf("snap %v, err %v", snap, err)
	}
	if n := r.router.Configures(); n != 0 {
		t.Errorf("%d changes sent for nothing", n)
	}
}

func TestChangeEditError(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	want := status.Error(codes.InvalidArgument, "x")
	_, err := r.dev.Change(context.Background(), func(*data.Node) (*data.Node, error) { return nil, want })
	if !errors.Is(err, want) || r.router.Configures() != 0 {
		t.Errorf("err = %v, changes sent %d", err, r.router.Configures())
	}
}

func TestChangeRefused(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	ctx := context.Background()
	refuse := ""
	r.router.OnConfigure = func([]native.Command, int) error {
		if refuse == "" {
			return nil
		}
		return errors.New(refuse)
	}
	refuse = "MTU must be between 68 and 16000\nValue validation failed\nSet failed\n"
	_, err := r.dev.Change(ctx, describe("dum0", "x"))
	if code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "MTU must be between") {
		t.Errorf("set failure: %v", err)
	}
	refuse = "VRF does not exist!\nCommit failed\n"
	_, err = r.dev.Change(ctx, describe("dum0", "x"))
	if code(err) != codes.Aborted || !strings.Contains(err.Error(), "VRF does not exist") {
		t.Errorf("commit failure: %v", err)
	}
	// The router starts its timer although the commit fails; it is stopped.
	if r.router.Pending() {
		t.Error("a commit that failed left the commit-confirm timer running")
	}
	refuse = ""
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); err != nil {
		t.Errorf("a change after refusals: %v", err)
	}
}

// Someone else's commit waits for its confirm on the router.
func TestForeignConfirmPending(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	if err := r.router.Apply([]native.Command{{Path: []string{"system", "host-name", "x"}}}, 5); err != nil {
		t.Fatal(err)
	}
	_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "Another confirm is pending") {
		t.Errorf("err = %v", err)
	}
	if !r.router.Pending() {
		t.Error("the gateway confirmed a commit that is not its own")
	}
}

func TestRebootRefused(t *testing.T) {
	ctx := context.Background()
	for _, config := range []string{`{}`, `{"system":{"config-management":{"commit-confirm":{"action":"reboot"}}}}`} {
		r := start(t, pinnedVersion, config, options(), nil)
		r.loaded(t)
		_, err := r.dev.Change(ctx, describe("dum0", "x"))
		if code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "allow-reboot") || !strings.Contains(err.Error(), "commit-confirm action reload") {
			t.Errorf("%s: err = %v", config, err)
		}
		if r.router.Configures() != 0 {
			t.Errorf("%s: a change was sent", config)
		}
	}
	allow := options()
	allow.AllowReboot = true
	r := start(t, pinnedVersion, `{}`, allow, nil)
	r.loaded(t)
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); err != nil {
		t.Errorf("with AllowReboot: %v", err)
	}
	off := options()
	off.Guard = 0
	r = start(t, pinnedVersion, `{}`, off, nil)
	r.loaded(t)
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); err != nil {
		t.Errorf("without guard: %v", err)
	}
	if r.router.ConfirmMinutes() != 0 || r.router.Pending() {
		t.Errorf("guard off: confirm minutes %d", r.router.ConfirmMinutes())
	}
}

// A change that cuts the gateway's own access: the request gets no answer.
func TestLostAfterConfigure(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	ctx := context.Background()
	r.router.DropConfigure = true
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); code(err) != codes.Unavailable {
		t.Fatalf("lost change: %v", err)
	}
	r.router.DropConfigure = false
	if _, err := r.dev.Change(ctx, describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change while one is unconfirmed: %v", err)
	}
	// The router reverts; the window passes.
	r.router.Expire()
	r.clock.Advance(time.Minute + 29*time.Second)
	if _, err := r.dev.Change(ctx, describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change before the window has passed: %v", err)
	}
	r.clock.Advance(2 * time.Second)
	snap, err := r.dev.Change(ctx, describe("dum1", "y"))
	if err != nil {
		t.Fatalf("change after the window: %v", err)
	}
	if got := string(data.RootJSON(snap.Tree, false)); strings.Contains(got, "dum0") || !strings.Contains(got, "dum1") {
		t.Errorf("tree after the revert = %s", got)
	}
}

// While a change is unconfirmed, a failed read withdraws the configuration.
func TestStaleWithdrawn(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.AfterConfigure = func() { r.router.SetDown(true) }
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); code(err) != codes.Unavailable {
		t.Fatalf("read back from a router that is down: %v", err)
	}
	testkit.Eventually(t, "the withdrawal", func() bool { return current(r.dev) == "" })
	if !r.router.Pending() {
		t.Error("the change was confirmed")
	}
	r.router.SetDown(false)
	r.loaded(t)
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change while one is unconfirmed: %v", err)
	}
}

func TestConfirmFails(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.OnConfirm = func() error { return errors.New("no") }
	_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if code(err) != codes.Internal {
		t.Fatalf("err = %v", err)
	}
	if got := current(r.dev); !strings.Contains(got, "dum0") {
		t.Errorf("served %s", got)
	}
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change after a failed confirm: %v", err)
	}
}

// A confirm that reached the router without an answer leaves the outcome
// unknown.
func TestConfirmUnanswered(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.DropConfirm = true
	_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if code(err) != codes.Unavailable || !strings.Contains(err.Error(), "outcome is unknown") {
		t.Fatalf("err = %v", err)
	}
	if r.router.Pending() || !strings.Contains(r.router.Config(), "dum0") {
		t.Errorf("router: %s, pending %v", r.router.Config(), r.router.Pending())
	}
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change after an unanswered confirm: %v", err)
	}
}

func TestSaveFails(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.OnSave = func() error { return errors.New("no") }
	_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if code(err) != codes.Internal {
		t.Fatalf("err = %v", err)
	}
	if got := current(r.dev); !strings.Contains(got, "dum0") || r.router.Pending() {
		t.Errorf("served %s, pending %v", got, r.router.Pending())
	}
	r.router.OnSave = nil
	// The retry finds the change on the router and still saves.
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil || r.router.Saved() != 1 {
		t.Errorf("retry after a failed save: %v, saved %d", err, r.router.Saved())
	}
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil || r.router.Saved() != 1 {
		t.Errorf("retry after the save: %v, saved %d", err, r.router.Saved())
	}
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); err != nil || r.router.Saved() != 2 {
		t.Errorf("change after a failed save: %v, saved %d", err, r.router.Saved())
	}
}

func TestNoSave(t *testing.T) {
	o := options()
	o.Save = false
	r := start(t, pinnedVersion, base, o, nil)
	r.loaded(t)
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil || r.router.Saved() != 0 {
		t.Errorf("err %v, saved %d", err, r.router.Saved())
	}
}

func TestTurns(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	var wg sync.WaitGroup
	for _, name := range []string{"dum0", "dum1"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.dev.Change(context.Background(), describe(name, "x")); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}()
	}
	wg.Wait()
	if got := r.router.Config(); !strings.Contains(got, "dum0") || !strings.Contains(got, "dum1") {
		t.Errorf("router holds %s", got)
	}

	hold, entered := make(chan struct{}), make(chan struct{})
	r.router.OnConfigure = func([]native.Command, int) error {
		close(entered)
		<-hold
		return nil
	}
	first := make(chan error, 1)
	go func() {
		_, err := r.dev.Change(context.Background(), describe("dum2", "x"))
		first <- err
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := r.dev.Change(ctx, describe("dum3", "x"))
		waiting <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-waiting; code(err) != codes.Canceled {
		t.Errorf("a change waiting for its turn: %v", err)
	}
	close(hold)
	if err := <-first; err != nil {
		t.Errorf("the change in progress: %v", err)
	}
}

// A change that was sent finishes although the caller gives up.
func TestChangeOutlivesCaller(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.router.OnConfigure = func([]native.Command, int) error {
		cancel()
		return nil
	}
	if _, err := r.dev.Change(ctx, describe("dum0", "x")); err != nil {
		t.Fatalf("err = %v", err)
	}
	if r.router.Pending() || r.router.Saved() != 1 {
		t.Errorf("pending %v, saved %d", r.router.Pending(), r.router.Saved())
	}
}

// A caller that gives up before the change is sent sends nothing.
func TestChangeCancelledBeforeSent(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	ctx, cancel := context.WithCancel(context.Background())
	edit := describe("dum0", "x")
	_, err := r.dev.Change(ctx, func(tree *data.Node) (*data.Node, error) {
		cancel()
		return edit(tree)
	})
	if code(err) != codes.Canceled || r.router.Configures() != 0 {
		t.Errorf("err = %v, %d changes sent", err, r.router.Configures())
	}
}

// setHTTPS is an edit of the router's own API, which the router commits
// after it has answered.
func setHTTPS(tree *data.Node) (*data.Node, error) {
	p, err := data.Resolve(vyos.Pinned().Root, []data.Elem{{Name: "vyos"}, {Name: "service"}, {Name: "https"}, {Name: "api"}, {Name: "rest"}, {Name: "debug"}})
	if err != nil {
		return nil, err
	}
	v, err := data.ParseFlag(p)
	if err != nil {
		return nil, err
	}
	return data.Update(tree, p, v)
}

// A change of the router's own API, which the router commits after its
// answer while its API restarts, holds once the API answers again.
func TestOwnAPIChange(t *testing.T) {
	for _, guard := range []int{1, 0} {
		o := options()
		o.Guard = guard
		r := start(t, pinnedVersion, base, o, nil)
		r.loaded(t)
		r.router.Restarting = 3
		snap, err := r.dev.Change(context.Background(), setHTTPS)
		if err != nil {
			t.Fatalf("guard %d: %v", guard, err)
		}
		if !strings.Contains(string(data.RootJSON(snap.Tree, false)), `"debug"`) || !strings.Contains(r.router.Config(), `"debug"`) {
			t.Errorf("guard %d: returned %s, router holds %s", guard, data.RootJSON(snap.Tree, false), r.router.Config())
		}
		if r.router.Restarting != 0 || r.router.Pending() || r.router.Saved() != 1 {
			t.Errorf("guard %d: restarting %d, pending %v, saved %d", guard, r.router.Restarting, r.router.Pending(), r.router.Saved())
		}
		if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil {
			t.Errorf("guard %d: the next change: %v", guard, err)
		}
	}
}

// A router that does not answer again after a change of its API within
// the change timeout reverts it: the outcome is unknown.
func TestOwnAPIChangeUnreached(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.Restarting = 1 << 30
	_, err := r.dev.Change(context.Background(), setHTTPS)
	if code(err) != codes.Unavailable || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
	if r.router.Saved() != 0 {
		t.Error("saved a change that was not confirmed")
	}
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change while one is unconfirmed: %v", err)
	}
}

// withKey is a router configuration whose API key gnmi is key.
func withKey(key string) string {
	return `{` + reload + `,"service":{"https":{"api":{"keys":{"id":{"gnmi":{"key":"` + key + `"}}}}}}}`
}

// setKey is an edit that sets the API key gnmi.
func setKey(key string) func(*data.Node) (*data.Node, error) {
	return func(tree *data.Node) (*data.Node, error) {
		p, err := data.Resolve(vyos.Pinned().Root, []data.Elem{{Name: "vyos"}, {Name: "service"}, {Name: "https"}, {Name: "api"}, {Name: "keys"},
			{Name: "id", Keys: map[string]string{"name": "gnmi"}}, {Name: "key"}})
		if err != nil {
			return nil, err
		}
		v, err := data.ParseScalar(p, key)
		if err != nil {
			return nil, err
		}
		return data.Update(tree, p, v)
	}
}

// keyHolder records the keys a change of the client's key saves.
type keyHolder struct {
	held, released int
	saved          []string
}

func (h *keyHolder) hold(context.Context) (func(context.Context, string) error, func(), error) {
	h.held++
	return func(_ context.Context, key string) error { h.saved = append(h.saved, key); return nil }, func() { h.released++ }, nil
}

// A change of the key the gateway signs in with switches the gateway to the
// new key once the router takes it, and keeps it.
func TestOwnKeyChange(t *testing.T) {
	var h keyHolder
	o := options()
	o.KeyID, o.HoldKey = "gnmi", h.hold
	r := start(t, pinnedVersion, base, o, func(router *vyosfake.Router) { router.SetConfig(withKey(router.Key)) })
	r.loaded(t)
	r.router.Restarting = 2
	if _, err := r.dev.Change(context.Background(), setKey("new-key")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.router.Config(), `"key":"new-key"`) || r.router.Pending() || r.router.Saved() != 1 {
		t.Errorf("router holds %s, pending %v, saved %d", r.router.Config(), r.router.Pending(), r.router.Saved())
	}
	if h.held != 1 || h.released != 1 || !slices.Equal(h.saved, []string{"new-key"}) {
		t.Errorf("held %d, released %d, saved %v", h.held, h.released, h.saved)
	}
	// The next change goes with the new key, which alone the router takes.
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil {
		t.Errorf("the next change: %v", err)
	}
	// A change of another key, or of none, leaves the gateway's alone.
	if _, err := r.dev.Change(context.Background(), describe("dum0", "y")); err != nil || h.held != 1 {
		t.Errorf("err %v, held %d", err, h.held)
	}
}

// A change of the key that the router reverts leaves the gateway with the
// old key, which the router takes again.
func TestOwnKeyChangeReverted(t *testing.T) {
	var h keyHolder
	o := options()
	o.KeyID, o.HoldKey = "gnmi", h.hold
	r := start(t, pinnedVersion, base, o, func(router *vyosfake.Router) { router.SetConfig(withKey(router.Key)) })
	r.loaded(t)
	r.router.Restarting = 1 << 30
	if _, err := r.dev.Change(context.Background(), setKey("new-key")); code(err) != codes.Unavailable {
		t.Fatalf("err = %v", err)
	}
	if len(h.saved) != 0 || h.released != 1 {
		t.Errorf("saved %v, released %d", h.saved, h.released)
	}
	r.router.Restarting = 0
	r.router.Expire()
	r.clock.Advance(time.Hour)
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil {
		t.Errorf("a change with the old key: %v", err)
	}
}

// While someone else's change of the API waits, the router answers a
// change before its commit: the change holds once confirmed.
func TestBackgroundAnswer(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.Background = true
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.router.Config(), `"dum0":{"description":"x"}`) || r.router.Pending() || r.router.Saved() != 1 {
		t.Errorf("router holds %s, pending %v, saved %d", r.router.Config(), r.router.Pending(), r.router.Saved())
	}
}

// The router's timer ran out before the confirm: the change is gone.
func TestConfirmTooLate(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.AfterConfigure = r.router.Expire
	_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
	if code(err) != codes.Unavailable {
		t.Fatalf("err = %v", err)
	}
	if r.router.Saved() != 0 {
		t.Error("saved a change that was not confirmed")
	}
}

// A change that may have reached the router has an unknown outcome, and
// changes are refused for a window. A request that gets no answer does not
// hold the gateway for longer than the change may take.
func TestChangeOutcomeUnknown(t *testing.T) {
	for _, c := range []struct {
		name    string
		prepare func(*testing.T, *rig)
		// send is done once the change is made, before it is sent.
		send func(*rig)
	}{
		{"closed without an answer", func(*testing.T, *rig) {}, func(r *rig) { r.router.SetDown(true) }},
		{"no answer in time", func(t *testing.T, r *rig) {
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			r.router.OnConfigure = func([]native.Command, int) error {
				<-release
				return nil
			}
		}, func(*rig) {}},
	} {
		r := start(t, pinnedVersion, base, options(), nil)
		c.prepare(t, r)
		r.loaded(t)
		edit := describe("dum0", "x")
		started := time.Now()
		_, err := r.dev.Change(context.Background(), func(tree *data.Node) (*data.Node, error) {
			c.send(r)
			return edit(tree)
		})
		if code(err) != codes.Unavailable || !strings.Contains(err.Error(), "the change was sent and its outcome is unknown") || time.Since(started) > 2*time.Second {
			t.Fatalf("%s: err = %v after %v", c.name, err, time.Since(started))
		}
		r.router.SetDown(false)
		// The router may hold the change: a read that fails withdraws what
		// is served.
		r.cut.set("/retrieve", true)
		testkit.Eventually(t, c.name+": the withdrawal", func() bool { return current(r.dev) == "" })
		r.cut.set("/retrieve", false)
		if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
			t.Errorf("%s: change while one is unconfirmed: %v", c.name, err)
		}
	}
}

// A request whose connection to the router cannot be made. The change, when
// it is that request, was not sent; the requests after it follow a change
// that the router got, and are answered as without the router.
func TestRouterUnreachable(t *testing.T) {
	const (
		retrieve   = "/retrieve"
		configure  = "/configure"
		configFile = "/config-file"
	)
	for _, c := range []struct {
		name  string
		guard int
		// The path cut before the change, once it is made, once the router
		// applied it.
		before, made, applied string
		want                  codes.Code
		message               string
		// unconfirmed says that the router waits for the confirm and the
		// gateway refuses changes for a window.
		unconfirmed bool
	}{
		{"the read before", 1, retrieve, "", "", codes.Unavailable, "cannot read the router before the change", false},
		{"the change", 1, "", configure, "", codes.Unavailable, "no connection to the router could be made and nothing was sent", false},
		{"the read after", 1, "", "", retrieve, codes.Unavailable, "cannot read the router after the change", true},
		{"the confirm", 1, "", "", configFile, codes.Internal, "the change holds but could not be confirmed", true},
		{"the save", 0, "", "", configFile, codes.Internal, "the change holds but could not be saved", false},
	} {
		o := options()
		o.Guard = c.guard
		r := start(t, pinnedVersion, base, o, nil)
		r.router.AfterConfigure = func() {
			r.cut.set(c.applied, true)
			r.router.AfterConfigure = nil
		}
		r.loaded(t)
		r.cut.set(c.before, true)
		edit := describe("dum0", "x")
		_, err := r.dev.Change(context.Background(), func(tree *data.Node) (*data.Node, error) {
			r.cut.set(c.made, true)
			return edit(tree)
		})
		if code(err) != c.want || !strings.Contains(err.Error(), c.message) || !strings.Contains(err.Error(), "connection refused") {
			t.Errorf("%s: err = %v, want %v: %s", c.name, err, c.want, c.message)
		}
		applied := r.router.Configures()
		if sent := c.before == "" && c.made == ""; (applied == 1) != sent {
			t.Errorf("%s: %d changes applied", c.name, applied)
		}
		if r.router.Pending() != c.unconfirmed {
			t.Errorf("%s: the router waits for a confirm: %v", c.name, r.router.Pending())
		}
		// Reads that fail withdraw what is served only when the router may
		// hold another configuration.
		r.cut.set(retrieve, true)
		refused := r.cut.refused()
		testkit.Eventually(t, c.name+": two reads that fail", func() bool { return r.cut.refused() >= refused+2 })
		if served := current(r.dev) != ""; served == c.unconfirmed {
			t.Errorf("%s: served while the router cannot be read: %v", c.name, served)
		}
		for _, path := range []string{retrieve, configure, configFile} {
			r.cut.set(path, false)
		}
		_, err = r.dev.Change(context.Background(), describe("dum1", "y"))
		if c.unconfirmed && code(err) != codes.FailedPrecondition || !c.unconfirmed && err != nil {
			t.Errorf("%s: the next change: %v", c.name, err)
		}
	}
}

// The window in which the router reverts starts when the commit ends, not
// when it was sent.
func TestPendingCountsFromTheAnswer(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.DropConfigure = true
	r.router.OnConfigure = func([]native.Command, int) error {
		r.clock.Advance(10 * time.Minute) // a slow commit
		return nil
	}
	if _, err := r.dev.Change(context.Background(), describe("dum0", "x")); code(err) != codes.Unavailable {
		t.Fatalf("err = %v", err)
	}
	r.router.DropConfigure, r.router.OnConfigure = false, nil
	if _, err := r.dev.Change(context.Background(), describe("dum1", "y")); code(err) != codes.FailedPrecondition {
		t.Errorf("change right after a slow commit was lost: %v", err)
	}
}

// The router decides by the configuration being committed how it reverts.
func TestRebootRefusedForTheNewConfiguration(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	_, err := r.dev.Change(context.Background(), func(tree *data.Node) (*data.Node, error) {
		p, err := data.Resolve(vyos.Pinned().Root, []data.Elem{{Name: "vyos"}, {Name: "system"}})
		if err != nil {
			return nil, err
		}
		return data.Delete(tree, p)
	})
	if code(err) != codes.FailedPrecondition || r.router.Configures() != 0 {
		t.Errorf("err = %v, changes sent %d", err, r.router.Configures())
	}
}

// The router may hold something else than was sent; that is logged, and no
// reason to fail.
func TestDifferenceLogged(t *testing.T) {
	r := start(t, pinnedVersion, base, options(), nil)
	r.loaded(t)
	r.router.AfterConfigure = func() {
		r.router.SetConfig(`{` + reload + `,"interfaces":{"dummy":{"dum0":{"description":"rewritten"}}}}`)
		r.router.AfterConfigure = nil
	}
	snap, err := r.dev.Change(context.Background(), describe("dum0", "secret-text"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data.RootJSON(snap.Tree, false)); !strings.Contains(got, "rewritten") {
		t.Errorf("returned %s", got)
	}
	if n := warnings(r.logs, "interfaces dummy dum0 description"); n != 1 {
		t.Errorf("%d warnings about the difference:\n%s", n, r.logs.String())
	}
	if strings.Contains(r.logs.String(), "secret-text") || strings.Contains(r.logs.String(), "rewritten") {
		t.Errorf("values are in the log:\n%s", r.logs.String())
	}
}

// A key that is part of the router's text does not hide what the text says:
// the refusal is read before the key is replaced in it.
func TestRefusalWithKeyInText(t *testing.T) {
	for _, c := range []struct {
		key     string
		prepare func(*testing.T, *rig)
		want    codes.Code
	}{
		{"failed", func(_ *testing.T, r *rig) {
			r.router.OnConfigure = func([]native.Command, int) error { return errors.New("VRF does not exist!\nCommit failed\n") }
		}, codes.Aborted},
		{"pending", func(t *testing.T, r *rig) {
			if err := r.router.Apply([]native.Command{{Path: []string{"system", "host-name", "x"}}}, 5); err != nil {
				t.Fatal(err)
			}
		}, codes.FailedPrecondition},
	} {
		r := start(t, pinnedVersion, base, options(), func(router *vyosfake.Router) { router.Key = c.key })
		r.loaded(t)
		c.prepare(t, r)
		_, err := r.dev.Change(context.Background(), describe("dum0", "x"))
		if code(err) != c.want || !strings.Contains(err.Error(), "[API key]") {
			t.Errorf("key %q: %v, want %v with the key replaced", c.key, err, c.want)
		}
	}
}
