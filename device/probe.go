package device

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// Ping pings host count times from the router, in vrf unless it is empty.
// It changes nothing and so takes no turn. An error carries a gRPC status.
func (d *Device) Ping(ctx context.Context, host string, count int, vrf string) (*vyosapi.Pinged, error) {
	p, err := d.api.Ping(ctx, host, count, vrf)
	return p, probeStatus(ctx, err)
}

// Traceroute traces the route from the router to host, in vrf unless it is
// empty. It changes nothing and so takes no turn. An error carries a gRPC
// status.
func (d *Device) Traceroute(ctx context.Context, host, vrf string) (*vyosapi.Traced, error) {
	tr, err := d.api.Traceroute(ctx, host, vrf)
	return tr, probeStatus(ctx, err)
}

// probeStatus is the status of the error of a probe in ctx.
func probeStatus(ctx context.Context, err error) error {
	var apiErr *vyosapi.Error
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case errors.As(err, &apiErr) && apiErr.Status < 500:
		return status.Errorf(codes.InvalidArgument, "the router refused the probe: %s", strings.TrimSpace(apiErr.Message))
	case errors.Is(err, vyosapi.ErrUnknownOutput):
		return status.Error(codes.Unknown, err.Error())
	}
	return status.Errorf(codes.Unavailable, "the probe from the router: %v", err)
}
