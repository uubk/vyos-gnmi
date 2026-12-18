package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/gnxi-kit/v2/testkit"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const testBase = 10 * time.Millisecond

var testSchema = (&schema.Schema{
	Module: "vyos-test-oper", State: true,
	Root: &schema.Node{Name: "test-oper", Kind: schema.Container, Children: []*schema.Node{
		{Name: "n", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32}},
	}},
}).Bind()

// pollRig runs a poller over an area whose Read the test decides.
type pollRig struct {
	t   *testing.T
	p   *Poller
	log *logRecorder

	mu      sync.Mutex
	now     time.Time
	calls   int
	err     error
	skipped []string
	notes   []string
	// prevs are the trees Read was handed.
	prevs []*data.Node
}

func (r *pollRig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *pollRig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

// answer sets what Read returns from now on.
func (r *pollRig) answer(err error, skipped ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err, r.skipped = err, skipped
}

// note sets what the area's Notes returns from now on.
func (r *pollRig) note(notes ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = notes
}

func (r *pollRig) currentNotes(*data.Node) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notes
}

func (r *pollRig) polls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *pollRig) read(_ context.Context, _ Querier, prev *data.Node) (*data.Node, []string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.prevs = append(r.prevs, prev)
	if r.err != nil {
		return nil, nil, r.err
	}
	tree, err := data.Build(testSchema.Root, []byte(`{"test-oper":{"n":1}}`))
	return tree, r.skipped, err
}

// newPollRig builds a poller; start runs it until the test ends.
func newPollRig(t *testing.T, every int) *pollRig {
	t.Helper()
	r := &pollRig{t: t, log: &logRecorder{}, now: time.Unix(1_800_000_000, 0)}
	log := slog.New(r.log)
	r.p = NewPoller(Area{Name: "test", Schema: testSchema, Every: every, Read: r.read, Notes: r.currentNotes}, &stubQuerier{}, testBase, log, NewRouterFaults(log), r.clock)
	return r
}

func (r *pollRig) start() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.p.Run(ctx)
	}()
	r.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			r.t.Error("Run did not return")
		}
	})
}

func (r *pollRig) snapshot() *data.Snapshot {
	snap, _ := r.p.Current()
	return snap
}

// morePolls waits for n further polls to have finished.
func (r *pollRig) morePolls(n int) {
	r.t.Helper()
	// One more than asked for: the last one counted may still run.
	target := r.polls() + n + 1
	testkit.Eventually(r.t, "further polls", func() bool { return r.polls() >= target })
}

func TestPollerPublishes(t *testing.T) {
	r := newPollRig(t, 1)
	snap, changed := r.p.Current()
	if snap != nil {
		t.Fatal("data before the first poll")
	}
	r.start()
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("the first poll did not publish")
	}
	first, changed := r.p.Current()
	if first == nil || plain(first.Tree) != `{"test-oper":{"n":1}}` || !first.Time.Equal(r.clock()) {
		t.Fatalf("first snapshot %+v", first)
	}
	// An unchanged poll publishes again.
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("the second poll did not publish")
	}
	if second := r.snapshot(); second == nil || second == first {
		t.Errorf("second snapshot %p, first %p", second, first)
	}
	// Each poll is handed the tree of the one before.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prevs[0] != nil || r.prevs[1] != first.Tree {
		t.Errorf("trees handed to Read: %v", r.prevs[:2])
	}
}

func TestPollerFailure(t *testing.T) {
	r := newPollRig(t, 1)
	r.start()
	testkit.Eventually(t, "data", func() bool { return r.snapshot() != nil })

	r.answer(errors.New("router down"))
	r.morePolls(3)
	if r.snapshot() == nil {
		t.Fatal("the data is withdrawn at once")
	}
	// Older than three intervals: withdrawn.
	r.advance(3*testBase + time.Millisecond)
	testkit.Eventually(t, "the withdrawal", func() bool { return r.snapshot() == nil })
	r.morePolls(3)
	if n := r.log.count("WARN cannot read the state area=test cause=router down"); n != 1 {
		t.Errorf("%d warnings of the cause:\n%s", n, r.log.all())
	}
	if n := r.log.count("withdrawn"); n != 1 {
		t.Errorf("%d records of the withdrawal:\n%s", n, r.log.all())
	}

	r.answer(nil)
	testkit.Eventually(t, "recovery", func() bool { return r.snapshot() != nil })
	r.morePolls(2)
	if n := r.log.count("INFO the state is read again area=test"); n != 1 {
		t.Errorf("%d records of the recovery:\n%s", n, r.log.all())
	}

	// Another cause is another warning.
	r.answer(errors.New("other trouble"))
	r.morePolls(2)
	if n := r.log.count("cause=other trouble"); n != 1 {
		t.Errorf("%d warnings of the second cause:\n%s", n, r.log.all())
	}
}

func TestPollerUnconfigured(t *testing.T) {
	r := newPollRig(t, 1)
	r.answer(&vyosapi.QueryError{Query: "ShowX", Name: "UnconfiguredSubsystem", Unconfigured: true, Message: "X is not configured"})
	r.start()
	testkit.Eventually(t, "data", func() bool { return r.snapshot() != nil })
	r.advance(time.Hour)
	r.morePolls(3)
	snap := r.snapshot()
	if snap == nil || plain(snap.Tree) != `{"test-oper":{}}` {
		t.Fatalf("snapshot %+v, want the empty tree", snap)
	}
	if n := r.log.count("INFO test is not configured on the router"); n != 1 || r.log.count("WARN") != 0 {
		t.Errorf("log:\n%s", r.log.all())
	}
	// Configured later: served, and said once more when it goes away.
	r.answer(nil)
	testkit.Eventually(t, "data of the area", func() bool { s := r.snapshot(); return s != nil && plain(s.Tree) != `{"test-oper":{}}` })
	r.answer(&vyosapi.QueryError{Query: "ShowX", Name: "UnconfiguredSubsystem", Unconfigured: true})
	testkit.Eventually(t, "the empty tree", func() bool { s := r.snapshot(); return s != nil && plain(s.Tree) == `{"test-oper":{}}` })
	if n := r.log.count("is not configured on the router"); n != 2 {
		t.Errorf("log:\n%s", r.log.all())
	}
}

func TestPollerUnconfiguredError(t *testing.T) {
	r := newPollRig(t, 1)
	r.answer(fmt.Errorf("bgp: %w", errUnconfigured))
	r.start()
	r.morePolls(2)
	snap := r.snapshot()
	if snap == nil || plain(snap.Tree) != plain(data.Empty(testSchema.Root)) {
		t.Fatalf("snapshot %+v, want the empty tree", snap)
	}
	if n := r.log.count("is not configured on the router"); n != 1 || r.log.count("cannot read the state") != 0 {
		t.Errorf("log:\n%s", r.log.all())
	}
}

func TestPollerNotes(t *testing.T) {
	r := newPollRig(t, 1)
	r.note("table too large")
	r.start()
	r.morePolls(3)
	if n := r.log.count("WARN table too large area=test"); n != 1 {
		t.Errorf("%d warnings of the note:\n%s", n, r.log.all())
	}
	r.note()
	r.morePolls(2)
	if n := r.log.count("INFO over: table too large area=test"); n != 1 || r.log.count("table too large") != 2 {
		t.Errorf("log after the note is gone:\n%s", r.log.all())
	}
	// It begins again: said again.
	r.note("table too large")
	r.morePolls(2)
	if n := r.log.count("WARN table too large"); n != 2 {
		t.Errorf("log after the note is back:\n%s", r.log.all())
	}
}

func TestPollerSkipped(t *testing.T) {
	r := newPollRig(t, 1)
	r.answer(nil, "item a mtu", "item b mtu")
	r.start()
	r.morePolls(3)
	if n := r.log.count("WARN values of the router do not fit the model and are left out area=test values=item a mtu, item b mtu"); n != 1 {
		t.Errorf("log:\n%s", r.log.all())
	}
	r.answer(nil, "item a mtu")
	r.morePolls(3)
	if n := r.log.count("left out"); n != 2 {
		t.Errorf("log after another set:\n%s", r.log.all())
	}
	r.answer(nil)
	r.morePolls(3)
	if n := r.log.count("left out"); n != 2 {
		t.Errorf("log after none:\n%s", r.log.all())
	}
	// The same values in another order, some of them twice: said once.
	r.answer(nil, "item b", "item a", "item b")
	r.morePolls(2)
	r.answer(nil, "item a", "item b")
	r.morePolls(2)
	if n := r.log.count("values=item a, item b"); n != 1 || r.log.count("left out") != 3 {
		t.Errorf("log after the same values in two orders:\n%s", r.log.all())
	}
}

func TestPollerBlockedRead(t *testing.T) {
	log := &logRecorder{}
	var mu sync.Mutex
	calls := 0
	read := func(ctx context.Context, _ Querier, _ *data.Node) (*data.Node, []string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	p := NewPoller(Area{Name: "test", Schema: testSchema, Every: 1, Read: read}, &stubQuerier{}, testBase, slog.New(log), NewRouterFaults(slog.New(log)), time.Now)
	if p.timeout != minTimeout {
		t.Errorf("timeout %v, want %v", p.timeout, minTimeout)
	}
	p.timeout = 3 * testBase
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()
	// The first poll is given up and a second one starts.
	testkit.Eventually(t, "a second poll", func() bool { mu.Lock(); defer mu.Unlock(); return calls >= 2 })
	if n := log.count("WARN cannot read the state area=test cause=no answer within"); n != 1 {
		t.Errorf("log:\n%s", log.all())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return")
	}
	if n := log.count("WARN"); n != 1 {
		t.Errorf("the end of the gateway is logged as a failure:\n%s", log.all())
	}
}

// TestPollerInterval: a poller polls every a.Every base intervals and gives
// a poll that long, but no less than minTimeout.
func TestPollerInterval(t *testing.T) {
	for _, c := range []struct {
		every          int
		base           time.Duration
		period, budget time.Duration
	}{
		{1, testBase, testBase, minTimeout},
		{3, testBase, 3 * testBase, minTimeout},
		{6, 10 * time.Second, time.Minute, time.Minute},
	} {
		discard := slog.New(slog.DiscardHandler)
		p := NewPoller(Area{Name: "test", Schema: testSchema, Every: c.every}, &stubQuerier{}, c.base, discard, NewRouterFaults(discard), time.Now)
		if p.every != c.period || p.timeout != c.budget {
			t.Errorf("every %d × %v: interval %v, timeout %v; want %v, %v", c.every, c.base, p.every, p.timeout, c.period, c.budget)
		}
	}
}

func TestAreas(t *testing.T) {
	seen := map[string]bool{}
	for _, a := range Areas(Options{}) {
		if a.Name == "" || a.Every < 1 || a.Read == nil || !a.Schema.State || a.Schema.Root.Module != a.Schema.Module {
			t.Errorf("area %+v", a)
		}
		if seen[a.Schema.Module] {
			t.Errorf("module %s twice", a.Schema.Module)
		}
		seen[a.Schema.Module] = true
	}
	if !seen["vyos-interfaces-oper"] {
		t.Error("no interfaces area")
	}
}
