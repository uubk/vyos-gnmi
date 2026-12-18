package gateway

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/metrics"
)

// metricsPrefix starts the names of the metrics of the gateway.
const metricsPrefix = "vyos_gnmi"

// outcome is how a change of a router ended, by the status of its error.
func outcome(err error) string {
	switch status.Code(err) {
	case codes.OK:
		return metrics.SetApplied
	case codes.Aborted:
		return metrics.SetFailed
	case codes.Unavailable, codes.Internal:
		return metrics.SetUnknown
	}
	return metrics.SetRefused
}

// targetStatuses tells how every configured target stands, without asking a
// router. A target with no snapshot is not ready and has no read timestamp.
func (f *routerSet) targetStatuses() []metrics.Status {
	statuses := f.statusesNow()
	out := make([]metrics.Status, len(statuses))
	for i, st := range statuses {
		out[i] = metrics.Status{Name: st.Name, Ready: !st.ConfigTime.IsZero(), LastRead: st.ConfigTime, ReadFailures: st.ReadFailures}
	}
	return out
}

// served is the label of the target a call reached: the name of a router the
// gateway serves, else metrics.GatewayLabel, as a caller names any it likes
// and each would be a series of its own.
func (f *routerSet) served(name string) string {
	f.mu.RLock()
	served := name != "" && f.byName[name] != nil
	f.mu.RUnlock()
	if served {
		return name
	}
	return metrics.GatewayLabel
}
