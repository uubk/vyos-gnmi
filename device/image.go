package device

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the router's time zone, wherever the gateway runs

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// Install has the router download the ISO image at url and install it, and
// returns the name the image is installed as. version, when given, names
// the image: one the router holds already is not installed again. activate
// makes the image the one the router boots next; otherwise that stays as
// it was. An error carries a gRPC status. Once the image is asked for, the
// install runs to its end, whatever becomes of ctx.
func (d *Device) Install(ctx context.Context, url, version string, activate bool) (string, error) {
	if !d.take(ctx) {
		return "", status.FromContextError(ctx.Err()).Err()
	}
	defer d.release()
	before, err := d.images(ctx)
	if err != nil {
		return "", err
	}
	if im := held(before, version); version != "" && im != nil {
		if activate {
			return version, d.setDefault(ctx, im)
		}
		return version, nil
	}
	if err := ctx.Err(); err != nil {
		return "", status.FromContextError(err).Err()
	}
	ctx = context.WithoutCancel(ctx)
	d.log.Info("adding a system image", "url", url)
	if err := d.api.AddImage(ctx, url); err != nil {
		var apiErr *vyosapi.Error
		switch {
		case errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest:
			return "", status.Errorf(codes.FailedPrecondition, "the router did not install the image: %s", strings.TrimSpace(apiErr.Message))
		case vyosapi.Unreached(err):
			return "", status.Errorf(codes.Unavailable, "no connection to the router could be made and nothing was sent: %v", err)
		}
		return "", status.Errorf(codes.Unavailable, "the image was asked for and its outcome is unknown: the router may install it and boot it next: %v", err)
	}
	after, err := d.images(ctx)
	if err != nil {
		return "", status.Errorf(codes.Unavailable, "the router installed the image and boots it next; its images cannot be read: %v", err)
	}
	var added string
	for _, im := range after {
		if held(before, im.Name) == nil {
			added = im.Name
		}
	}
	if added == "" {
		return "", status.Error(codes.Internal, "the router answered that it installed the image, and holds no new one")
	}
	d.log.Info("system image added", "name", added)
	if activate {
		return added, nil
	}
	// The router boots an image it installs next; the one before stays.
	for _, im := range before {
		if im.Default && held(after, im.Name) != nil {
			if err := d.api.SetDefaultImage(ctx, im.Name); err != nil {
				return added, status.Errorf(codes.Internal, "the image %s is installed and the router boots it next: %v", added, err)
			}
		}
	}
	return added, nil
}

// Activate makes the router boot the image of the name next, and reboots it
// unless noReboot. A router that runs the image already is left as it is.
// An error carries a gRPC status; NotFound says that the router holds no
// such image.
func (d *Device) Activate(ctx context.Context, name string, noReboot bool) error {
	if !d.take(ctx) {
		return status.FromContextError(ctx.Err()).Err()
	}
	defer d.release()
	images, err := d.images(ctx)
	if err != nil {
		return err
	}
	im := held(images, name)
	switch {
	case im == nil:
		return status.Errorf(codes.NotFound, "the router holds no image %q", name)
	case im.Running:
		return d.setDefault(ctx, im)
	case !noReboot && d.unsaved:
		return status.Error(codes.FailedPrecondition, "a change holds whose save failed: a reboot would lose it")
	}
	if err := d.setDefault(ctx, im); err != nil || noReboot {
		return err
	}
	d.log.Warn("rebooting the router into another system image", "name", name)
	if err := d.reboot(ctx, 0); err != nil {
		st := status.Convert(err)
		return status.Errorf(st.Code(), "the router boots %s next; %s", name, st.Message())
	}
	return nil
}

// Reboot reboots the router after delay, which is whole minutes, now when
// 0. force reboots although a change holds whose save failed. An error
// carries a gRPC status.
func (d *Device) Reboot(ctx context.Context, delay time.Duration, force bool) error {
	if !d.take(ctx) {
		return status.FromContextError(ctx.Err()).Err()
	}
	defer d.release()
	switch {
	case d.pending():
		return errPending
	case d.unsaved && !force:
		return status.Error(codes.FailedPrecondition, "a change holds whose save failed: a reboot would lose it; force reboots all the same")
	}
	d.log.Warn("rebooting the router", "in", delay)
	return d.reboot(ctx, int(delay/time.Minute))
}

// zonePath is the router's time zone, UTC when not set.
var zonePath = []data.Elem{{Name: "system"}, {Name: "time-zone"}}

// ScheduledShutdown returns the reboot or poweroff the router has
// scheduled, nil for none. An error carries a gRPC status.
func (d *Device) ScheduledShutdown(ctx context.Context) (*vyosapi.Shutdown, error) {
	snap, _ := d.Current()
	if snap == nil {
		return nil, status.Error(codes.Unavailable, "the configuration of the router, which holds its time zone, is not read")
	}
	loc := time.UTC
	if name, ok := leaf(snap.Tree, zonePath); ok {
		var err error
		if loc, err = time.LoadLocation(name); err != nil {
			return nil, status.Errorf(codes.Internal, "the time zone of the router: %v", err)
		}
	}
	s, err := d.api.ScheduledShutdown(ctx, loc)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "cannot read the reboot the router has scheduled: %v", err)
	}
	return s, nil
}

// CancelReboot cancels the reboot or poweroff the router has scheduled. An
// error carries a gRPC status.
func (d *Device) CancelReboot(ctx context.Context) error {
	if !d.take(ctx) {
		return status.FromContextError(ctx.Err()).Err()
	}
	defer d.release()
	d.log.Info("cancelling the reboot of the router")
	if err := d.api.CancelReboot(ctx); err != nil {
		return status.Errorf(codes.Unavailable, "cannot cancel the reboot: %v", err)
	}
	return nil
}

// Running returns the name of the system image the router runs.
func (d *Device) Running(ctx context.Context) (string, error) {
	images, err := d.api.Images(ctx)
	if err != nil {
		return "", status.Errorf(codes.Unavailable, "cannot read the system images of the router: %v", err)
	}
	for _, im := range images {
		if im.Running {
			return im.Name, nil
		}
	}
	return "", status.Error(codes.Unavailable, "the router lists no image as running")
}

// reboot has the router reboot in the minutes, now when 0. The caller
// holds the turn.
func (d *Device) reboot(ctx context.Context, minutes int) error {
	ctx = context.WithoutCancel(ctx)
	// The router may hold another configuration once it is back.
	d.setStale()
	if err := d.api.Reboot(ctx, minutes); err != nil {
		var apiErr *vyosapi.Error
		switch {
		case errors.As(err, &apiErr):
			return status.Errorf(codes.Internal, "the router refused to reboot: %s", strings.TrimSpace(apiErr.Message))
		case vyosapi.Unreached(err):
			return status.Errorf(codes.Unavailable, "no connection could be made to reboot the router: %v", err)
		}
		return status.Errorf(codes.Unavailable, "the reboot was sent without an answer: the router may be rebooting: %v", err)
	}
	return nil
}

// images reads the images of the router, with no unconfirmed change on it.
func (d *Device) images(ctx context.Context) ([]vyosapi.Image, error) {
	if d.pending() {
		return nil, errPending
	}
	images, err := d.api.Images(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "cannot read the system images of the router: %v", err)
	}
	return images, nil
}

// setDefault makes the router boot im next. VyOS 2026.11.26-0016-rolling
// refuses to set the image it boots next already.
func (d *Device) setDefault(ctx context.Context, im *vyosapi.Image) error {
	if im.Default {
		return nil
	}
	if err := d.api.SetDefaultImage(ctx, im.Name); err != nil {
		return status.Errorf(codes.Unavailable, "cannot make the router boot %s next: %v", im.Name, err)
	}
	return nil
}

// held is the image of the name, nil for none.
func held(images []vyosapi.Image, name string) *vyosapi.Image {
	i := slices.IndexFunc(images, func(im vyosapi.Image) bool { return im.Name == name })
	if i < 0 {
		return nil
	}
	return &images[i]
}
