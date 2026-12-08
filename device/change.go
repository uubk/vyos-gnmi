package device

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/tree"
	native "github.com/uubk/vyos-gnmi/data"
	"github.com/uubk/vyos-gnmi/vyosapi"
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

// ownAPI is the part of the configuration that the router's API serves
// from. VyOS 2026.11.26-0016-rolling commits a change of it after its
// answer and restarts the API. Nothing tells when the commit is done: the
// configuration it shows is the one being committed. Its commit-confirm in
// that path is not dependable either, and the next change is committed
// along with one that still waits.
var ownAPI = []string{"service", "https"}

// errPending refuses what would go to the router while a change of it is
// unconfirmed.
var errPending = status.Error(codes.FailedPrecondition, "an unconfirmed change is pending: the router reverts it by itself, try again after the commit-confirm window")

// actionPath is where the router says how it reverts an unconfirmed commit.
var actionPath = []string{"system", "config-management", "commit-confirm", "action"}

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

	if touches(cmds, ownAPI) {
		return nil, status.Error(codes.FailedPrecondition,
			"a change of \"service https\", which the router's API runs on, is not made through the gateway: the router commits it after its answer, and nothing tells when or whether. Make it on the router")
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
	if background {
		// Someone else's change of the API waited in the router's session:
		// the router commits both after its answer.
		d.unconfirmed()
		return nil, status.Error(codes.Unavailable, "the router commits this change after its answer, together with a change of its API that was waiting: its outcome is unknown")
	}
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
	d.clearStale()
	d.reportDifference(wanted, after.Tree)
	if err := d.save(ctx); err != nil {
		return nil, err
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

// touches reports whether a command changes something at or below prefix.
func touches(cmds []native.Command, prefix []string) bool {
	for _, c := range cmds {
		if len(c.Path) >= len(prefix) && slices.Equal(c.Path[:len(prefix)], prefix) {
			return true
		}
	}
	return false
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

// leaf is the value of the leaf at the path of names under the root of
// tree, false when it has none.
func leaf(tree *data.Node, names []string) (string, bool) {
	elems := []data.Elem{{Name: tree.Schema().Name}}
	for _, name := range names {
		elems = append(elems, data.Elem{Name: name})
	}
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
