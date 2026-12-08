package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	kitaccess "github.com/uubk/gnxi-kit/access"
	"github.com/uubk/gnxi-kit/store"
	data "github.com/uubk/gnxi-kit/tree"
	"github.com/uubk/vyos-gnmi/fleet"
)

// targetsFormat describes the targets file for the help of its flag.
const targetsFormat = `{"gateway": {"defaults": {"tls-insecure": true}, "target": [{"name": "core-1", "address": "https://192.0.2.1"}]}}, ` +
	`the JSON of vyos-gnmi-gateway without the API keys, where address is the URL of the router's HTTP API, tls-insecure skips the check of its certificate, ` +
	`and a member of the defaults holds for every target that states none of its own`

// targetsKey is the name of the targets file in the settings.
const targetsKey = "gateway.json"

// targetSet is the targets of the gateway: the targets file as it serves it,
// where an API key it keeps reads as fleet.Redacted; the API keys it keeps in
// the secrets; and the routers in force.
type targetSet struct {
	doc     fleet.Doc
	keys    fleet.Keys
	inForce []fleet.Target
}

// readTargets reads the targets file of the settings and the API key of
// each of its targets from the secrets.
func readTargets(ctx context.Context, at kitaccess.Places) (targetSet, error) {
	var t targetSet
	raw, err := at.Settings.Load(ctx, targetsKey)
	if err != nil {
		return t, fmt.Errorf("-%s: %w", kitaccess.FlagSettings, err)
	}
	if t.doc, err = fleet.ParseFile(raw); err != nil {
		return t, fmt.Errorf("-%s %s: %w", kitaccess.FlagSettings, targetsKey, err)
	}
	// The names are checked before a key is read: a name is part of the name
	// of its secret.
	if err := t.doc.Check(); err != nil {
		return t, fmt.Errorf("-%s: %w", kitaccess.FlagSettings, err)
	}
	t.keys = fleet.Keys{}
	for _, e := range t.doc.Targets {
		if t.keys[e.Name], err = store.Secret(ctx, at.Secrets, fleet.APIKeyPrefix+e.Name); err != nil {
			return t, fmt.Errorf("-%s: %w", kitaccess.FlagSecrets, err)
		}
	}
	if t.inForce, err = t.doc.Routers(t.keys); err != nil {
		return t, fmt.Errorf("-%s: %w", kitaccess.FlagSettings, err)
	}
	t.doc = t.doc.Redacted()
	return t, nil
}

// merge returns the targets a Set leaves whose edit of the tree of Config is
// wanted. A change that leaves no router is refused: a Delete of the root
// without a target, as a client of one router sends it, reaches the gateway.
func (t targetSet) merge(wanted *data.Node) (targetSet, error) {
	var next targetSet
	doc, err := fleet.Read(wanted)
	if err != nil {
		return next, err
	}
	if len(doc.Targets) == 0 && len(t.inForce) > 0 {
		return next, errors.New("a change of the gateway leaves it no router; the last one is removed from the targets file")
	}
	if next.doc, next.keys, err = fleet.Merge(t.doc, t.keys, doc); err != nil {
		return next, err
	}
	if next.inForce, err = next.doc.Routers(next.keys); err != nil {
		return next, err
	}
	return next, nil
}

// keys are the API keys that differ between was and next, by their names in
// the secrets: changed holds those next states, removed nil for those that
// was keeps and next does not.
func keys(was, next fleet.Keys) (changed, removed map[string][]byte) {
	changed, removed = map[string][]byte{}, map[string][]byte{}
	for name := range was {
		if _, ok := next[name]; !ok {
			removed[fleet.APIKeyPrefix+name] = nil
		}
	}
	for name, key := range next {
		if was[name] != key {
			changed[fleet.APIKeyPrefix+name] = []byte(key)
		}
	}
	return changed, removed
}

// statusPoll is how often the statuses of the routers are read for the
// gateway's own model.
const statusPoll = time.Second

// statusesNow are how the gateway stands with the routers.
func (f *routerSet) statusesNow() []fleet.Status {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]fleet.Status, len(f.routers))
	for i, r := range f.routers {
		out[i] = fleet.Status{Name: r.Name, Status: r.dev.Status()}
		if snap, _ := r.dev.Current(); snap != nil {
			out[i].ConfigTime = snap.Time
		}
	}
	return out
}

// publishState publishes the statuses of the routers unless they are
// those of last, and returns them.
func (f *routerSet) publishState(last []fleet.Status) ([]fleet.Status, error) {
	now := f.statusesNow()
	if last != nil && slices.Equal(now, last) {
		return now, nil
	}
	tree, err := fleet.StateTree(now)
	if err != nil {
		return last, err
	}
	f.state.Publish(&data.Snapshot{Tree: tree, Time: time.Now()})
	return now, nil
}

// warn logs what is weak about how the routers are reached, and the members
// they run with.
func (f *routerSet) warn(targets []fleet.Target) {
	for _, t := range targets {
		u, _ := url.Parse(t.Address)
		if t.TLSInsecure {
			f.log.Warn("the router's certificate is not verified", "target", t.Name)
		}
		if u.Scheme == "http" {
			f.log.Warn("the router is reached over HTTP: its API key and configuration cross the network in clear text", "target", t.Name)
		}
		f.log.Info("serving a router", "target", t.Name, "router", u.Redacted(), "guard-minutes", t.Guard, "save", t.Save,
			"allow-reboot", t.AllowReboot, "reread", t.Reread, "state-poll", t.StatePoll,
			"state-max-routes", t.StateMaxRoutes, "state-max-bgp-prefixes", t.StateMaxBGPPrefixes)
	}
}

// ownConfig is fleet.Config as a gNMI source that takes changes: a change
// of the routers.
type ownConfig struct{ f *routerSet }

func (c ownConfig) Current() (*data.Snapshot, <-chan struct{}) { return c.f.config.Current() }

// Change makes the gateway serve the routers the edited tree names: it
// writes their API keys to the secrets and them to the targets file, stops
// those removed or changed once their changes in progress end, and starts
// those added or changed. Keys read back as redacted stay as fleet.Merge
// says; those no target keeps any more are removed from the secrets after the
// targets file. A change that leaves no router is refused: a Delete of the
// root without a target, as a client of one router sends it, reaches the
// gateway.
func (c ownConfig) Change(ctx context.Context, edit func(*data.Node) (*data.Node, error)) (*data.Snapshot, error) {
	f := c.f
	select {
	case f.changing <- struct{}{}:
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	defer func() { <-f.changing }()
	f.mu.RLock()
	refused := f.refused
	f.mu.RUnlock()
	if f.ctx == nil || f.ctx.Err() != nil || refused != nil {
		return nil, errStopping
	}
	snap, _ := f.config.Current()
	wanted, err := edit(snap.Tree)
	if err != nil {
		return nil, err
	}
	next, err := f.targets.merge(wanted)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	raw, err := fleet.FileJSON(next.doc)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	tree, err := fleet.Tree(next.doc)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	// A caller that goes away does not cut the writes short, which would
	// leave unknown what the settings and the secrets hold. A key is in the
	// secrets before the targets file names its router.
	write := context.WithoutCancel(ctx)
	changed, removed := keys(f.targets.keys, next.keys)
	if len(changed) > 0 {
		if err := f.o.at.Secrets.Save(write, changed); err != nil {
			return nil, status.Errorf(codes.Internal, "the API keys cannot be written, nothing is changed: %v", err)
		}
	}
	if err := store.SaveJSON(write, f.o.at.Settings, targetsKey, json.RawMessage(raw)); err != nil {
		return nil, status.Errorf(codes.Internal, "the targets file cannot be written, nothing is changed: %v", err)
	}
	if len(removed) > 0 {
		if err := f.o.at.Secrets.Save(write, removed); err != nil {
			f.log.Warn("the API keys no target keeps stay in the secrets", "error", err)
		}
	}
	f.apply(next)
	snap = &data.Snapshot{Tree: tree, Time: time.Now()}
	f.config.Publish(snap)
	return snap, nil
}
