package device

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	// pendingSlack is added to the commit-confirm window before an
	// unconfirmed change counts as reverted.
	pendingSlack = 30 * time.Second
	actionReload = "reload"
	// differencesLogged bounds the paths named when the router holds
	// something else than was sent.
	differencesLogged = 10
)

// errPending refuses what would go to the router while a change of it is
// unconfirmed.
var errPending = status.Error(codes.FailedPrecondition, "an unconfirmed change is pending: the router reverts it by itself, try again after the commit-confirm window")

// actionPath is where the router says how it reverts an unconfirmed commit.
var actionPath = []data.Elem{{Name: "system"}, {Name: "config-management"}, {Name: "commit-confirm"}, {Name: "action"}}

// keyPath is where the router holds the API key of the entry id.
func keyPath(id string) []data.Elem {
	return []data.Elem{{Name: "service"}, {Name: "https"}, {Name: "api"}, {Name: "keys"}, {Name: "id", Keys: map[string]string{"name": id}}, {Name: "key"}}
}

// Change reads the configuration, makes the router hold what edit returns
// for it, and returns the configuration read back. An error carries a gRPC
// status; one of edit passes unchanged. Once the change is sent it runs to
// its end, whatever becomes of ctx.
func (d *Device) Change(ctx context.Context, edit func(*data.Node) (*data.Node, error)) (*data.Snapshot, error) {
	if !d.take(ctx) {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	defer d.release()
	if d.pending() {
		return nil, errPending
	}
	before, err := d.read(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "cannot read the router before the change: %v", err)
	}
	wanted, err := edit(before.Tree)
	if err != nil {
		return nil, err
	}
	cmds := native.Commands(before.Tree, wanted)
	if len(cmds) == 0 {
		// A save that failed is owed: the client that retries the
		// change finds the router holding it already.
		if d.unsaved {
			if err := d.save(ctx); err != nil {
				return nil, err
			}
		}
		return before, nil
	}
	// The router reverts as the configuration being committed says; the
	// one it holds counts too, in case the commit does not get that far.
	if d.o.Guard > 0 && !d.o.AllowReboot && !(revertsByReload(before.Tree) && revertsByReload(wanted)) {
		return nil, status.Error(codes.FailedPrecondition,
			"the router reverts an unconfirmed commit by reboot, or would after this change: keep \"set system config-management commit-confirm action reload\" configured on it, or state allow-reboot for the router in the targets file")
	}

	// The client's key changes with the router's: VyOS takes the new one
	// once it has committed the change.
	oldKey, newKey := d.api.Key(), ""
	if d.o.KeyID != "" {
		was, _ := leaf(before.Tree, keyPath(d.o.KeyID))
		if is, ok := leaf(wanted, keyPath(d.o.KeyID)); ok && is != was {
			newKey = is
		}
	}
	var saveKey func(context.Context, string) error
	if newKey != "" && d.o.HoldKey != nil {
		save, release, err := d.o.HoldKey(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		saveKey = save
	}

	// Nothing is sent once ctx ends.
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	ctx = context.WithoutCancel(ctx)
	d.setStale()
	sendCtx, cancel := context.WithTimeout(ctx, d.o.ChangeTimeout)
	background, err := d.api.Configure(sendCtx, cmds, d.o.Guard)
	cancel()
	if err != nil {
		var apiErr *vyosapi.Error
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest {
			return nil, d.refused(ctx, apiErr)
		}
		if vyosapi.Unreached(err) {
			d.clearStale()
			return nil, status.Errorf(codes.Unavailable, "no connection to the router could be made and nothing was sent: %v", err)
		}
		d.unconfirmed()
		return nil, status.Errorf(codes.Unavailable, "the change was sent and its outcome is unknown: %v", err)
	}
	if newKey != "" {
		d.api.SetKey(newKey)
	}
	var after *data.Snapshot
	if background {
		after, err = d.afterRestart(ctx)
	} else {
		after, err = d.confirmed(ctx)
	}
	if err != nil {
		// With the guard the router reverts the change, its key with it.
		if newKey != "" && d.o.Guard > 0 {
			d.api.SetKey(oldKey)
		}
		return nil, err
	}
	var keyErr error
	if saveKey != nil {
		if err := saveKey(ctx, newKey); err != nil {
			d.log.Error("the router holds a new API key the gateway cannot keep: it loses the router when it restarts", "err", err)
			keyErr = status.Errorf(codes.Internal, "the change holds but its new API key cannot be kept, the gateway loses the router when it restarts: %v", err)
		}
	}
	d.clearStale()
	d.reportDifference(wanted, after.Tree)
	if err := d.save(ctx); err != nil {
		return nil, err
	}
	if keyErr != nil {
		return nil, keyErr
	}
	return after, nil
}

// readBack reads the router after a change. With the guard, the confirm
// has to reach the router within the window that starts with the commit:
// the read takes at most half of it.
func (d *Device) readBack(ctx context.Context) (*data.Snapshot, error) {
	if d.o.Guard > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(d.o.Guard)*time.Minute/2)
		defer cancel()
	}
	return d.read(ctx)
}

// confirmed reads the router back after a change it committed before its
// answer and, with the guard, confirms it.
func (d *Device) confirmed(ctx context.Context) (*data.Snapshot, error) {
	after, err := d.readBack(ctx)
	if err != nil {
		d.unconfirmed()
		return nil, status.Errorf(codes.Unavailable, "cannot read the router after the change: %v", err)
	}
	if d.o.Guard > 0 {
		stopped, err := d.api.Confirm(ctx)
		if err != nil {
			d.unconfirmed()
			var apiErr *vyosapi.Error
			if errors.As(err, &apiErr) || vyosapi.Unreached(err) {
				return nil, status.Errorf(codes.Internal, "the change holds but could not be confirmed, the router reverts it: %v", err)
			}
			return nil, status.Errorf(codes.Unavailable, "the change holds and its confirm was sent without an answer: the router reverts it unless the confirm reached it, its outcome is unknown: %v", err)
		}
		if !stopped {
			d.unconfirmed()
			return nil, status.Error(codes.Unavailable, "the router had no commit waiting for the confirm: the change was reverted before it could be confirmed")
		}
	}
	return after, nil
}

// afterRestart waits for a change the router commits after its answer.
// VyOS 2026.11.26-0016-rolling does so for a change of "service https",
// and for any change while one of it waits in its session, and restarts
// its API; the configuration it shows meanwhile is the one being
// committed. With the guard the change holds once a confirm stops the
// timer, which starts when the commit ends; without, once the router can
// be read. Either needs the router reachable as the change leaves it.
func (d *Device) afterRestart(ctx context.Context) (*data.Snapshot, error) {
	wait, cancel := context.WithTimeout(ctx, d.o.ChangeTimeout)
	defer cancel()
	// last is what the last attempt before the deadline met.
	last := errors.New("no commit waited for the confirm")
	for {
		var err error
		if d.o.Guard == 0 {
			var after *data.Snapshot
			if after, err = d.read(wait); err == nil {
				return after, nil
			}
		} else {
			var stopped bool
			if stopped, err = d.api.Confirm(wait); err == nil && stopped {
				break
			}
		}
		if err != nil && wait.Err() == nil {
			last = err
		}
		select {
		case <-wait.Done():
			d.unconfirmed()
			return nil, status.Errorf(codes.Unavailable, "the router commits this change after its answer and was not reached as the change leaves it within %v, the router reverts it unless a confirm reached it: %v", d.o.ChangeTimeout, last)
		case <-time.After(d.o.Retry):
		}
	}
	after, err := d.read(ctx)
	if err != nil {
		d.unsaved = d.o.Save
		return nil, status.Errorf(codes.Unavailable, "the change holds but the router cannot be read after it: %v", err)
	}
	return after, nil
}

// save saves the configuration when the gateway saves after a change. A
// save that fails is owed until one succeeds.
func (d *Device) save(ctx context.Context) error {
	if !d.o.Save {
		return nil
	}
	if err := d.api.Save(ctx); err != nil {
		d.unsaved = true
		return status.Errorf(codes.Internal, "the change holds but could not be saved: %v", err)
	}
	d.unsaved = false
	return nil
}

// refused is the error for a change the router answered with a refusal.
func (d *Device) refused(ctx context.Context, apiErr *vyosapi.Error) error {
	d.clearStale()
	message := strings.TrimSpace(apiErr.Message)
	switch {
	case apiErr.ConfirmPending:
		return status.Errorf(codes.FailedPrecondition, "the router waits for the confirm of another commit: %s", message)
	case !apiErr.CommitFailed:
		return status.Errorf(codes.InvalidArgument, "the router refused the change: %s", message)
	}
	// VyOS 2026.11.26-0016-rolling starts the commit-confirm timer although
	// the commit failed; left running it refuses the next commit and
	// reloads the configuration.
	if d.o.Guard > 0 {
		if _, err := d.api.Confirm(ctx); err != nil {
			d.unconfirmed()
			d.log.Warn("cannot stop the commit-confirm timer of a commit that failed", "err", err)
		}
	}
	return status.Errorf(codes.Aborted, "the router failed to commit the change, nothing was applied: %s", message)
}

func (d *Device) setStale() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stale = true
}

func (d *Device) clearStale() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stale = false
}

// unconfirmed notes a change the router may hold, or may yet commit,
// without it being confirmed. With the guard the router reverts it within
// the window after its commit, which is no later than now.
func (d *Device) unconfirmed() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stale = true
	if d.o.Guard > 0 {
		d.pendingUntil = d.o.Now().Add(time.Duration(d.o.Guard)*time.Minute + pendingSlack)
		d.log.Warn("a change is unconfirmed; the router reverts it, changes are refused meanwhile", "until", d.pendingUntil)
	}
}

// reportDifference logs where the router holds something else than was
// sent: it rewrites some values on commit. Paths only, values may be secret.
func (d *Device) reportDifference(wanted, held *data.Node) {
	updates, deletes := data.Leaves(wanted, held, data.Top(wanted.Schema()))
	var paths []string
	for _, u := range updates {
		paths = append(paths, pathText(u.Path))
	}
	for _, p := range deletes {
		paths = append(paths, pathText(p))
	}
	if len(paths) == 0 {
		return
	}
	more := max(len(paths)-differencesLogged, 0)
	d.log.Warn("after the change the router holds something else than was sent", "paths", strings.Join(paths[:len(paths)-more], ", "), "more", more)
}

// pathText writes a path below the top container as names and keys.
func pathText(p data.Path) string {
	var parts []string
	for _, e := range p.Elems()[1:] {
		parts = append(parts, e.Name)
		for _, key := range e.Keys {
			parts = append(parts, key)
		}
	}
	return strings.Join(parts, " ")
}

// revertsByReload reports whether a router with the configuration reloads
// to revert an unconfirmed commit; by default it reboots.
func revertsByReload(tree *data.Node) bool {
	action, ok := leaf(tree, actionPath)
	return ok && action == actionReload
}

// leaf is the value of the leaf at the path under the root of tree, false
// when it has none.
func leaf(tree *data.Node, path []data.Elem) (string, bool) {
	elems := append([]data.Elem{{Name: tree.Schema().Name}}, path...)
	p, err := data.Resolve(tree.Schema(), elems)
	if err != nil {
		return "", false
	}
	n, ok := data.Lookup(tree, p)
	if !ok || len(n.Values()) == 0 {
		return "", false
	}
	return n.Values()[0], true
}
