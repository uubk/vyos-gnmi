package fleet

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/device"
)

func dateLeaf(name, help string) *schema.Node {
	n := leaf(name, schema.String, help)
	n.YANGType = "yang:date-and-time;"
	return n
}

// State is the schema of how the gateway stands with its targets.
var State = module("vyos-gnmi-gateway-oper", "gateway-oper", "How a gNMI gateway stands with the routers it serves.", true,
	list(leaf("reachable", schema.Boolean, "Whether the last read or poll of the device succeeded"),
		dateLeaf("since", "When reachability last changed; absent before the first read ends"),
		leaf("error", schema.String, "Why the last read failed, while reads fail"),
		leaf("software-version", schema.String, "The build the router reported last"),
		dateLeaf("config-time", "When the configuration served was read; absent while none is served"),
		leaf("read-failures", schema.Uint64, "Periodic reads of the configuration that failed"),
		leaf("pending-until", schema.Uint64, "When the router has reverted an unconfirmed change for sure, in seconds since the epoch; absent without one")))

// Status is how the gateway stands with a target.
type Status struct {
	Name string
	device.Status
	ConfigTime time.Time
}

// StateTree is the tree of State for the statuses of the targets.
func StateTree(statuses []Status) (*data.Node, error) {
	entries := []map[string]any{}
	for _, st := range statuses {
		e := map[string]any{keyName: st.Name}
		if !st.Since.IsZero() {
			e["reachable"] = st.Reachable
			e["since"] = st.Since.UTC().Format(time.RFC3339Nano)
		}
		if st.Error != "" && !st.Reachable {
			e["error"] = st.Error
		}
		if st.Version != "" {
			e["software-version"] = st.Version
		}
		if !st.ConfigTime.IsZero() {
			e["config-time"] = st.ConfigTime.UTC().Format(time.RFC3339Nano)
		}
		e["read-failures"] = st.ReadFailures
		if !st.PendingUntil.IsZero() {
			e["pending-until"] = st.PendingUntil.Unix()
		}
		entries = append(entries, e)
	}
	raw, err := json.Marshal(map[string]any{State.Root.Name: map[string]any{listName: entries}})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", State.Module, err)
	}
	return build(State, raw)
}
