package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/gnmi"
	kitgnoi "github.com/uubk/gnxi-kit/v2/gnoi"
	"github.com/uubk/gnxi-kit/v2/metrics"
	"github.com/uubk/gnxi-kit/v2/target"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/device"
	"github.com/uubk/vyos-gnmi/v2/fleet"
	"github.com/uubk/vyos-gnmi/v2/gnoi"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/state"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// errNoTarget answers a call that names no router.
var errNoTarget = status.Errorf(codes.InvalidArgument,
	"the call names no target: name the router in the target of the gNMI prefix, or in the metadata %s of other calls", auth.TargetKey)

// errGone answers a call for a router that was removed or changed.
func errGone(name string) error {
	return status.Errorf(codes.Unavailable, "the target %q was changed or removed: call again", name)
}

// router is a target the gateway serves: its device, its state pollers and
// the gNMI server of their models, which run as long as life.
type router struct {
	fleet.Target
	dev     *tracked
	pollers []*state.Poller
	gnmi    *gnmi.Server
	gnoi    kitgnoi.Backend
	life    context.Context
	end     context.CancelCauseFunc
	running sync.WaitGroup
	// transport is that of the router's API.
	transport *http.Transport
}

// routerSet is the routers the gateway serves, and its own model, which it
// serves as the target "" and through which the routers are changed.
type routerSet struct {
	o      options
	schema *vyos.Config
	log    *slog.Logger
	// models name the models the targets in force serve; Capabilities lists
	// them.
	models []string
	// registry holds the metrics; sets counts the changes a Set asked of
	// the routers, by router and outcome.
	registry *metrics.Registry
	sets     *metrics.Targets
	own      *gnmi.Server
	// config holds fleet.Config, state fleet.State.
	config, state data.Published
	// ctx is the lifetime of the routers, set by run.
	ctx      context.Context
	statuses sync.WaitGroup

	// changing holds a token while the one change of the routers in
	// progress, which alone writes targets, runs; a Set waits for it as
	// long as its call.
	changing chan struct{}
	// targets are the targets file as served, the API keys it keeps, and
	// the routers in force.
	targets targetSet

	mu sync.RWMutex
	// routers are in the order of the targets file.
	routers []*router
	byName  map[string]*router
	// refused is why every change is refused, once the gateway stops.
	refused error
}

// newRouterSet sets up the routers of the targets, which serve the models of
// the schema and, where a target polls state, of the state areas.
func newRouterSet(o options, s *vyos.Config, log *slog.Logger) (*routerSet, error) {
	f := &routerSet{o: o, schema: s, log: log, byName: map[string]*router{}, changing: make(chan struct{}, 1),
		registry: &metrics.Registry{}, targets: o.targets}
	f.sets = metrics.NewTargets(f.registry, metricsPrefix, f.targetStatuses)
	tree, err := fleet.Tree(o.targets.doc)
	if err != nil {
		return nil, err
	}
	f.config.Publish(&data.Snapshot{Tree: tree, Time: time.Now()})
	for _, t := range o.targets.inForce {
		r := f.newRouter(t, time.Time{})
		f.routers = append(f.routers, r)
		f.byName[t.Name] = r
	}
	f.models = modelsOf(s, o.targets.inForce)
	if _, err := f.publishState(nil); err != nil {
		return nil, err
	}
	f.own = gnmi.NewServer(gnmi.Model{Schema: fleet.Config, Source: ownConfig{f}}, log,
		gnmi.Model{Schema: fleet.State, Source: &f.state})
	return f, nil
}

// modelsOf names the models the targets serve, in their order: the
// configuration's, those of the state areas where a target polls state, and
// the gateway's own.
func modelsOf(s *vyos.Config, targets []fleet.Target) []string {
	models := []string{s.Module}
	if slices.ContainsFunc(targets, func(t fleet.Target) bool { return t.StatePoll > 0 }) {
		for _, a := range state.Areas(state.Options{}) {
			models = append(models, a.Schema.Module)
		}
	}
	return append(models, fleet.Config.Module, fleet.State.Module)
}

// newRouter sets up the router of a target; start runs it. pending is the
// PendingUntil of the device before it at the same address.
func (f *routerSet) newRouter(t fleet.Target, pending time.Time) *router {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	switch {
	case t.CertSHA256 != "":
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // The leaf pin replaces CA and hostname checks.
			VerifyConnection: func(s tls.ConnectionState) error {
				if fmt.Sprintf("%x", sha256.Sum256(s.PeerCertificates[0].Raw)) != t.CertSHA256 {
					return fmt.Errorf("router certificate SHA-256 mismatch")
				}
				return nil
			},
		}
	case t.CA != "":
		roots := x509.NewCertPool()
		roots.AppendCertsFromPEM([]byte(t.CA)) // Fleet validation requires a certificate in the PEM.
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	case t.TLSInsecure:
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // asked for with tls-insecure
	}
	api := vyosapi.New(t.Address, t.APIKey, &http.Client{Transport: transport})
	tlog := f.log.With("target", t.Name)
	r := &router{Target: t, transport: transport, dev: track(device.New(api, f.schema,
		device.Options{Reread: t.Reread, Guard: t.Guard, AllowReboot: t.AllowReboot, Save: t.Save, PendingUntil: pending,
			KeyID: t.APIKeyID, HoldKey: f.holdKey(t.Name)}, tlog),
		func(err error) { f.sets.Set(t.Name, outcome(err)) })}
	// One poller per state area. They ask the router beside the device's
	// reads and changes, never in their turn: a change does not wait for a
	// state query.
	var stateModels []gnmi.Model
	if t.StatePoll > 0 {
		faults := state.NewRouterFaults(tlog)
		for _, a := range state.Areas(state.Options{MaxRoutes: t.StateMaxRoutes, MaxBGPPrefixes: t.StateMaxBGPPrefixes}) {
			p := state.NewPoller(a, api, t.StatePoll, tlog, faults, time.Now)
			r.pollers = append(r.pollers, p)
			stateModels = append(stateModels, gnmi.Model{Schema: a.Schema, Source: p})
		}
	}
	r.gnmi = gnmi.NewServer(gnmi.Model{Schema: f.schema.Schema, Source: r.dev}, tlog, stateModels...)
	r.gnoi = gnoi.New(t.Name, r.dev, tlog)
	return r
}

// holdKey waits for the turn to change the targets, which a change of the
// API key of the router of the target name needs. save writes the key to
// the secrets and makes it the target's, without starting the router
// again: its client carries the key already.
func (f *routerSet) holdKey(name string) func(context.Context) (func(context.Context, string) error, func(), error) {
	return func(ctx context.Context) (func(context.Context, string) error, func(), error) {
		select {
		case f.changing <- struct{}{}:
		case <-ctx.Done():
			return nil, nil, status.FromContextError(ctx.Err()).Err()
		}
		save := func(ctx context.Context, key string) error {
			if err := f.o.at.Secrets.Save(ctx, map[string][]byte{fleet.APIKeyPrefix + name: []byte(key)}); err != nil {
				return fmt.Errorf("write the API key to the secrets: %w", err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			keys := maps.Clone(f.targets.keys)
			keys[name] = key
			inForce := slices.Clone(f.targets.inForce)
			for i := range inForce {
				if inForce[i].Name == name {
					inForce[i].APIKey = key
				}
			}
			f.targets.keys, f.targets.inForce = keys, inForce
			if r := f.byName[name]; r != nil {
				r.APIKey = key
			}
			return nil
		}
		return save, func() { <-f.changing }, nil
	}
}

// start runs the router until ctx ends or the router is stopped.
func (r *router) start(ctx context.Context) {
	r.life, r.end = context.WithCancelCause(ctx)
	r.running.Go(func() { r.dev.Run(r.life) })
	for _, p := range r.pollers {
		r.running.Go(func() { p.Run(r.life) })
	}
}

// stop refuses the changes not sent with why, waits for those sent, and
// stops the router.
func (r *router) stop(why error) {
	r.dev.drain(why)
	r.end(why)
	r.running.Wait()
	r.transport.CloseIdleConnections()
}

// server returns the gNMI server of the target of the name for the call of
// ctx, once gate lets the call reach it, and the target's lifetime.
func (f *routerSet) server(ctx context.Context, gate *auth.Gate, name string) (*gnmi.Server, context.Context, error) {
	r, life, err := target.Resolve(ctx, name, "", gate.Target, f.lookup)
	if err != nil {
		return nil, nil, err
	}
	return r.gnmi, life, nil
}

func (f *routerSet) lookup(name string) (*router, context.Context, error) {
	if name == "" {
		return &router{gnmi: f.own}, context.Background(), nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	r := f.byName[name]
	if r == nil {
		return nil, nil, status.Errorf(codes.NotFound, "the gateway serves no target %q", name)
	}
	return r, r.life, nil
}

func (f *routerSet) called(ctx context.Context, gate *auth.Gate) (*router, context.Context, error) {
	return target.Resolve(ctx, "", "", func(ctx context.Context, name string) error {
		if name == "" {
			return errNoTarget
		}
		return gate.Target(ctx, name)
	}, f.lookup)
}

// run runs the routers, and keeps the statuses current, until ctx ends.
func (f *routerSet) run(ctx context.Context) {
	f.changing <- struct{}{}
	defer func() { <-f.changing }()
	f.ctx = ctx
	for _, r := range f.routers {
		r.start(ctx)
	}
	f.statuses.Go(func() {
		tick := time.NewTicker(statusPoll)
		defer tick.Stop()
		var last []fleet.Status
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			var err error
			if last, err = f.publishState(last); err != nil {
				f.log.Error("the statuses of the routers cannot be served", "err", err)
			}
		}
	})
}

// wait waits for the routers and the statuses to stop once the context of
// run ended.
func (f *routerSet) wait() {
	f.mu.RLock()
	routers := slices.Clone(f.routers)
	f.mu.RUnlock()
	for _, r := range routers {
		r.running.Wait()
	}
	f.statuses.Wait()
}

// refuse makes every change not sent from now on fail with why, also on
// routers added later.
func (f *routerSet) refuse(why error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused = why
	for _, r := range f.routers {
		r.dev.refuse(why)
	}
}

// drain waits for the changes in progress on every router, refusing new
// ones with why, once a change of the routers in progress ended: so wait
// sees every router started.
func (f *routerSet) drain(why error) {
	f.changing <- struct{}{}
	defer func() { <-f.changing }()
	f.mu.RLock()
	routers := slices.Clone(f.routers)
	f.mu.RUnlock()
	var wg sync.WaitGroup
	for _, r := range routers {
		wg.Go(func() { r.dev.drain(why) })
	}
	wg.Wait()
}

// apply makes the routers those of next: a router whose members in force
// differ is started again. The caller holds changing.
func (f *routerSet) apply(next targetSet) {
	targets := next.inForce
	keep := map[string]bool{}
	for _, t := range targets {
		if old, ok := f.byName[t.Name]; ok && old.Target == t {
			keep[t.Name] = true
		}
	}
	// Those removed or changed stay served while they drain, refusing new
	// changes with errGone, and are replaced in one step after.
	var gone []*router
	f.mu.RLock()
	for name, r := range f.byName {
		if !keep[name] {
			gone = append(gone, r)
		}
	}
	f.mu.RUnlock()
	var wg sync.WaitGroup
	for _, r := range gone {
		f.log.Info("stopping a router of the targets", "target", r.Name)
		wg.Go(func() { r.stop(errGone(r.Name)) })
	}
	wg.Wait()
	models := modelsOf(f.schema, targets)
	var added []fleet.Target
	routers := make([]*router, 0, len(targets))
	byName := map[string]*router{}
	f.mu.Lock()
	for _, t := range targets {
		r := f.byName[t.Name]
		if !keep[t.Name] {
			// The router reverts an unconfirmed change whichever device
			// asks it.
			var pending time.Time
			if r != nil && r.Address == t.Address {
				pending = r.dev.Status().PendingUntil
			}
			r = f.newRouter(t, pending)
			if f.refused != nil {
				r.dev.refuse(f.refused)
			}
			r.start(f.ctx)
			added = append(added, t)
		}
		byName[t.Name] = r
		routers = append(routers, r)
	}
	f.routers, f.byName = routers, byName
	f.targets, f.models = next, models
	f.mu.Unlock()
	f.warn(added)
}
