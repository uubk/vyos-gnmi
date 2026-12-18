// Package device keeps the configuration of one router current and changes
// it: one commit per change, which the router reverts by itself unless the
// gateway can still reach it afterwards.
package device

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	defaultReread = 5 * time.Minute
	defaultRetry  = time.Second
	// maxRetry bounds the delay between attempts to read a router that
	// does not answer.
	maxRetry = 30 * time.Second
	// pendingPoll is how often the router is read while a change is
	// unconfirmed.
	pendingPoll          = 5 * time.Second
	defaultChangeTimeout = 5 * time.Minute
	// readTimeout bounds one read of the router, which holds the turn.
	readTimeout = time.Minute
	// staleAfter is the number of reread intervals after which a
	// configuration that cannot be read again is withdrawn.
	staleAfter = 3
)

type Options struct {
	// Reread is how often the router is read again; 5 minutes when 0.
	Reread time.Duration
	// Retry is the delay before the first new attempt after a read that
	// failed, doubling up to 30 seconds, and between the attempts to reach
	// the router while it commits a change after its answer. One second
	// when 0.
	Retry time.Duration
	// Guard is the commit-confirm window in minutes; 0 turns the guard off.
	Guard int
	// AllowReboot lets a change go to a router that reverts by reboot.
	AllowReboot bool
	// ChangeTimeout bounds the wait for the router's answer to a change.
	// The guard window when 0, or 5 minutes without guard.
	ChangeTimeout time.Duration
	// Save saves the configuration after a change that holds.
	Save bool
	// PendingUntil is when the router has reverted for sure a change an
	// earlier Device of it left unconfirmed; zero when there is none.
	PendingUntil time.Time
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// KeyID is the entry of "service https api keys id" whose key the
	// client carries: a change of that key changes the client's once the
	// change is sent. Empty for none.
	KeyID string
	// HoldKey, when set, is called before a change of the client's key is
	// sent and waits for the turn to change it. save keeps the new key once
	// the change holds; release ends the turn. An error carries a gRPC
	// status.
	HoldKey func(ctx context.Context) (save func(ctx context.Context, key string) error, release func(), err error)
}

type Device struct {
	api    *vyosapi.Client
	schema *vyos.Config
	o      Options
	log    *slog.Logger

	// turn is held by the one read or change in progress.
	turn chan struct{}

	published data.Published

	mu sync.Mutex
	// stale says the router may hold another configuration than published: a
	// change is in progress or its outcome unknown.
	stale bool
	// pendingUntil is when an unconfirmed change has been reverted by the
	// router for sure; zero when there is none.
	pendingUntil time.Time
	// status is how reads of the router went, but for PendingUntil.
	status Status

	// Owned by the holder of the turn.
	readFailure  string
	unknownPaths string
	versionKnown bool
	// unsaved says that a change holds whose save failed.
	unsaved bool
}

func New(api *vyosapi.Client, s *vyos.Config, o Options, log *slog.Logger) *Device {
	if o.Reread <= 0 {
		o.Reread = defaultReread
	}
	if o.Retry <= 0 {
		o.Retry = defaultRetry
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ChangeTimeout <= 0 {
		o.ChangeTimeout = defaultChangeTimeout
		if o.Guard > 0 {
			o.ChangeTimeout = time.Duration(o.Guard) * time.Minute
		}
	}
	return &Device{api: api, schema: s, o: o, log: log, turn: make(chan struct{}, 1), pendingUntil: o.PendingUntil}
}

// Current returns the configuration, nil while none is loaded or it is
// withdrawn, and a channel that is closed when the next one is published.
func (d *Device) Current() (*data.Snapshot, <-chan struct{}) {
	return d.published.Current()
}

// Run reads the router again and again until ctx ends.
func (d *Device) Run(ctx context.Context) {
	retry := d.o.Retry
	for {
		if !d.take(ctx) {
			return
		}
		_, err := d.readPeriodic(ctx)
		d.release()
		wait := d.o.Reread
		switch {
		case err != nil:
			wait = retry
			retry = min(2*retry, max(maxRetry, d.o.Retry))
		case d.pending():
			wait = min(wait, pendingPoll)
			retry = d.o.Retry
		default:
			retry = d.o.Retry
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (d *Device) take(ctx context.Context) bool {
	select {
	case d.turn <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (d *Device) release() { <-d.turn }

// Status is how the device stands with its router.
type Status struct {
	// Reachable says that the last read of the router worked.
	Reachable bool
	// Since is when the router began to answer, or to fail; zero before
	// the first read ends.
	Since time.Time
	// Error is the cause of the read that failed last, while reads fail.
	Error string
	// Version is the build the router reported last; "" while none did.
	Version string
	// ReadFailures counts periodic reads of the configuration that failed.
	ReadFailures uint64
	// PendingUntil is when an unconfirmed change is reverted by the router
	// for sure; zero for none.
	PendingUntil time.Time
}

// Status tells how the device stands with its router.
func (d *Device) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.status
	if d.pendingLocked() {
		st.PendingUntil = d.pendingUntil
	}
	return st
}

// reached records how a read of the router went: cause is empty for one
// that worked.
func (d *Device) reached(cause string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ok := cause == ""
	if d.status.Since.IsZero() || d.status.Reachable != ok {
		d.status.Since = d.o.Now()
	}
	d.status.Reachable, d.status.Error = ok, cause
}

// pending reports whether an unconfirmed change may still be on the router.
func (d *Device) pending() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pendingLocked()
}

func (d *Device) pendingLocked() bool {
	if d.pendingUntil.IsZero() {
		return false
	}
	if d.o.Now().Before(d.pendingUntil) {
		return true
	}
	d.pendingUntil = time.Time{}
	return false
}

// readPeriodic reads the router and counts a failure of a periodic read.
func (d *Device) readPeriodic(ctx context.Context) (*data.Snapshot, error) {
	snap, err := d.read(ctx)
	if err != nil && ctx.Err() == nil {
		d.mu.Lock()
		d.status.ReadFailures++
		d.mu.Unlock()
	}
	return snap, err
}

// read reads the router and publishes what it holds. The caller holds the
// turn.
func (d *Device) read(ctx context.Context) (*data.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	raw, err := d.api.Config(ctx)
	if err != nil {
		d.readFailed(ctx, err)
		return nil, err
	}
	tree, unknown, err := native.FromVyOS(d.schema.Root, raw)
	if err != nil {
		d.readFailed(ctx, err)
		return nil, err
	}
	if d.readFailure != "" {
		d.readFailure = ""
		d.log.Info("the router answers again")
	}
	d.reached("")
	d.reportUnknown(unknown)
	d.checkVersion(ctx)
	snap := &data.Snapshot{Tree: tree, Time: d.o.Now()}
	if !d.pending() {
		d.mu.Lock()
		d.stale = false
		d.mu.Unlock()
	}
	d.published.Publish(snap)
	return snap, nil
}

// readFailed logs a new cause once, and withdraws the configuration when it
// can no longer be trusted.
func (d *Device) readFailed(ctx context.Context, err error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	d.versionKnown = false
	cause := err.Error()
	var apiErr *vyosapi.Error
	if errors.As(err, &apiErr) && apiErr.KeyRefused() {
		cause = vyosapi.KeyRefusedCause
	}
	if cause != d.readFailure {
		d.readFailure = cause
		d.log.Warn("cannot read the router", "cause", cause)
	}
	d.reached(cause)
	pending := d.pending()
	snap, _ := d.published.Current()
	d.mu.Lock()
	withdraw := snap != nil && (d.stale || pending || d.o.Now().Sub(snap.Time) > staleAfter*d.o.Reread)
	d.mu.Unlock()
	if withdraw {
		d.log.Warn("the configuration is withdrawn: the router may hold another one by now")
		d.published.Publish(nil)
	}
}

func (d *Device) reportUnknown(unknown [][]string) {
	var paths []string
	for _, p := range unknown {
		paths = append(paths, strings.Join(p, " "))
	}
	text := strings.Join(paths, ", ")
	if text == d.unknownPaths {
		return
	}
	d.unknownPaths = text
	if text != "" {
		d.log.Warn("the router holds configuration the schema does not know; it is not served", "paths", text)
	}
}

// checkVersion warns once per stretch of reachability when the router runs
// another build than the schema describes.
func (d *Device) checkVersion(ctx context.Context) {
	if d.versionKnown {
		return
	}
	version, err := d.api.Version(ctx)
	if err != nil {
		return
	}
	d.versionKnown = true
	d.mu.Lock()
	d.status.Version = version
	d.mu.Unlock()
	if version != d.schema.Pin.Version {
		d.log.Warn(fmt.Sprintf("the router runs VyOS %s, the schema describes %s: its configuration may differ from the schema", version, d.schema.Pin.Version))
	}
}
