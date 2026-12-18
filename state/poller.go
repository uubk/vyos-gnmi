package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	// minTimeout is the least time one poll is given.
	minTimeout = 30 * time.Second
	// withdrawAfter is how many intervals data is served after the poll
	// that read it, while later polls fail.
	withdrawAfter = 3
	// cannotRead says that a poll failed.
	cannotRead = "cannot read the state"
	// causeNoGraphQL is logged for a router without GraphQL.
	causeNoGraphQL = "GraphQL is not enabled on the router (set service https api graphql)"
)

// routerStatuses are the statuses the router's API answers as a whole, like
// 502 while it restarts.
var routerStatuses = []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}

// RouterFaults logs the causes of the router that keep areas from being
// read for all pollers that share it: a cause once when the first area has
// it, and the fault's end once when no area has a cause of the router any
// more. Two causes at once are each logged once. It is safe for concurrent
// use.
type RouterFaults struct {
	log *slog.Logger

	mu sync.Mutex
	// causes are the router's causes by the area that has one.
	causes map[string]string
}

// NewRouterFaults returns the faults of one router, logged to log.
func NewRouterFaults(log *slog.Logger) *RouterFaults {
	return &RouterFaults{log: log, causes: map[string]string{}}
}

// failed notes that the router's cause keeps the area from being read.
func (f *RouterFaults) failed(area, cause string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	had := false
	for _, c := range f.causes {
		had = had || c == cause
	}
	f.causes[area] = cause
	if !had {
		f.log.Warn(cannotRead, "cause", cause)
	}
}

// cleared notes that the area is read, or fails for a cause of its own:
// read says which. The fault's end is logged as the router answering only
// when the area was read.
func (f *RouterFaults) cleared(area string, read bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.causes[area]; !ok {
		return
	}
	delete(f.causes, area)
	switch {
	case len(f.causes) > 0:
	case read:
		f.log.Info("the router answers state queries again")
	default:
		f.log.Info("no area fails for a cause of the router any more")
	}
}

// routerCause returns the cause of a failure that is not about one area:
// no connection, a key the router refuses, no GraphQL, or a status its API
// answers as a whole, like 502 while it restarts. "" for any other, and
// for a request that got no answer in time: one query may be slow.
func routerCause(err error) string {
	var urlErr *url.Error
	var apiErr *vyosapi.Error
	switch {
	case errors.As(err, &urlErr):
		if vyosapi.Unreached(err) || !errors.Is(err, context.DeadlineExceeded) {
			return urlErr.Error()
		}
	case errors.As(err, &apiErr):
		switch {
		case apiErr.KeyRefused():
			return vyosapi.KeyRefusedCause
		case apiErr.NoGraphQL():
			return causeNoGraphQL
		case slices.Contains(routerStatuses, apiErr.Status):
			return firstLine(apiErr.Error())
		}
	}
	return ""
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// Poller keeps one area current. It is a gnmi.Source.
type Poller struct {
	area Area
	q    Querier
	// every is the time between two polls, timeout what one poll is given.
	every, timeout time.Duration
	log            *slog.Logger
	faults         *RouterFaults
	now            func() time.Time

	published data.Published

	// Owned by Run.
	prev *data.Node
	// failure, skipped, notes and unconfigured are what was logged last, so
	// that each is logged once.
	failure, skipped string
	notes            []string
	unconfigured     bool
}

// NewPoller returns a poller that reads the area every a.Every × base. faults
// is shared by the pollers of one router; now gives the time of a snapshot.
func NewPoller(a Area, q Querier, base time.Duration, log *slog.Logger, faults *RouterFaults, now func() time.Time) *Poller {
	every := time.Duration(a.Every) * base
	return &Poller{
		area: a, q: q, every: every, timeout: max(every, minTimeout),
		log: log.With("area", a.Name), faults: faults, now: now,
	}
}

// Current returns the state, nil while none is loaded or it is withdrawn,
// and a channel that is closed at the next publish.
func (p *Poller) Current() (*data.Snapshot, <-chan struct{}) {
	return p.published.Current()
}

// Run polls the router until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	for {
		p.poll(ctx)
		timer := time.NewTimer(p.every)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// poll reads the area once and publishes what it holds. An area whose
// service is not configured is served empty; any other failure keeps the
// data for a while.
func (p *Poller) poll(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, p.timeout)
	defer cancel()
	tree, skipped, err := p.area.Read(ctx, p.q, p.prev)
	var qe *vyosapi.QueryError
	switch {
	case err == nil:
		p.unconfigured = false
		p.reportSkipped(skipped)
		p.reportNotes(tree)
	case errors.Is(err, errUnconfigured) || errors.As(err, &qe) && qe.Unconfigured:
		tree = data.Empty(p.area.Schema.Root)
		if !p.unconfigured {
			p.unconfigured = true
			p.log.Info(p.area.Name + " is not configured on the router")
		}
	default:
		if parent.Err() == nil {
			p.failed(err)
		}
		return
	}
	p.faults.cleared(p.area.Name, true)
	if p.failure != "" {
		p.failure = ""
		p.log.Info("the state is read again")
	}
	p.prev = tree
	p.published.Publish(&data.Snapshot{Tree: tree, Time: p.now()})
}

// failed logs a new cause once, the router's with the other areas, and
// withdraws data that is too old.
func (p *Poller) failed(err error) {
	if cause := routerCause(err); cause != "" {
		p.faults.failed(p.area.Name, cause)
	} else {
		p.faults.cleared(p.area.Name, false)
		cause = firstLine(err.Error())
		if errors.Is(err, context.DeadlineExceeded) {
			cause = fmt.Sprintf("no answer within %v", p.timeout)
		}
		if cause != p.failure {
			p.failure = cause
			p.log.Warn(cannotRead, "cause", cause)
		}
	}
	if snap, _ := p.Current(); snap != nil && p.now().Sub(snap.Time) > withdrawAfter*p.every {
		p.log.Warn("the state is withdrawn: the router may be in another one by now")
		p.prev = nil
		p.published.Publish(nil)
	}
}

// reportSkipped logs what was left out when it is not what was left out at
// the poll before, whatever the order of the router's answer.
func (p *Poller) reportSkipped(skipped []string) {
	skipped = slices.Clone(skipped)
	slices.Sort(skipped)
	text := strings.Join(slices.Compact(skipped), ", ")
	if text == p.skipped {
		return
	}
	p.skipped = text
	if text != "" {
		p.log.Warn("values of the router do not fit the model and are left out", "values", text)
	}
}

// reportNotes logs a condition of the tree when it begins and when it ends.
func (p *Poller) reportNotes(tree *data.Node) {
	if p.area.Notes == nil {
		return
	}
	notes := p.area.Notes(tree)
	for _, n := range notes {
		if !slices.Contains(p.notes, n) {
			p.log.Warn(n)
		}
	}
	for _, n := range p.notes {
		if !slices.Contains(notes, n) {
			p.log.Info("over: " + n)
		}
	}
	p.notes = notes
}
