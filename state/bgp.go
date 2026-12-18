package state

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	querySummaryBgp   = "ShowSummaryBgp"
	queryNeighborsBgp = "ShowNeighborsBgp"

	// fieldNeighbor is the field that names a neighbour: its address, or
	// the interface of an unnumbered one.
	fieldNeighbor = "neighbor"
	// fieldNeighborAddr is its address, which names one without the other
	// field in the log.
	fieldNeighborAddr = "neighbor_addr"
	// fieldFamilies holds a neighbour's address families by name.
	fieldFamilies = "address_family_info"
	fieldStats    = "message_stats"
)

// A neighbour's running timers are not in the model: they change at every
// poll. The counters of message-stats do, as counters.
var bgpSchema = module("bgp", "BGP of the default VRF of a VyOS router, as it reports it.",
	list("family", "name", "Address families, like ipv4_unicast",
		append(
			leaves(schema.String, "router-id", "vrf-name"),
			leaves(schema.Uint32, "as", "rib-count", "peer-count", "failed-peers", "displayed-peers", "total-peers", "dynamic-peers")...)...),
	list("neighbor", "address", "Neighbours by their address; an unnumbered one by its interface",
		append(append(append(
			leaves(schema.String, "neighbor-addr", "hostname", "bgp-state", "local-role", "remote-role", "remote-router-id",
				"local-router-id", "software-version", "last-reset-due-to", "bgp-connection",
				"host-local", "host-foreign", "nexthop", "nexthop-global", "nexthop-local"),
			leaf("nbr-external-link", schema.Boolean)),
			leaves(schema.Uint32, "remote-as", "local-as", "bgp-version", "bgp-timer-up-established-epoch",
				"bgp-timer-hold-time-msecs", "bgp-timer-keep-alive-interval-msecs",
				"connections-established", "connections-dropped", "last-reset-code",
				"port-local", "port-foreign", "external-bgp-nbr-max-hops-away")...),
			container("message-stats", append(
				leaves(schema.Uint32, "depth-inq", "depth-outq"),
				leaves(schema.Counter64, "opens-sent", "opens-recv", "notifications-sent", "notifications-recv",
					"updates-sent", "updates-recv", "keepalives-sent", "keepalives-recv",
					"route-refresh-sent", "route-refresh-recv", "capability-sent", "capability-recv",
					"total-sent", "total-recv")...)...),
			list("family", "name", "Address families of the neighbour",
				leaves(schema.Uint32, "accepted-prefix-counter", "sent-prefix-counter")...))...))

func bgp() Area {
	return Area{Name: "bgp", Schema: bgpSchema, Every: 1, Read: readBGP}
}

// readBGPSummary asks the summary, the families by name. The summary of VyOS
// 2026.11.26-0016-rolling is {} without "protocols bgp" and with BGP that
// has no neighbour, which is errUnconfigured.
func readBGPSummary(ctx context.Context, q Querier) (object, error) {
	summary, err := queryObject(ctx, q, querySummaryBgp, "")
	if err != nil {
		return nil, err
	}
	if len(summary) == 0 {
		return nil, fmt.Errorf("%s: %w", querySummaryBgp, errUnconfigured)
	}
	return summary, nil
}

// readBGP asks the summary for the families and then the neighbours. The
// summary's peers are keyed by an address with "_" for its separators, so
// the neighbours are read from their own query.
func readBGP(ctx context.Context, q Querier, _ *data.Node) (*data.Node, []string, error) {
	summary, err := readBGPSummary(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var b builder
	top := map[string]any{}
	s := bgpSchema.Root.Child("family")
	var families []any
	for _, name := range slices.Sorted(maps.Keys(summary)) {
		family := asObject(summary[name])
		if family == nil {
			b.skip("family " + name)
			continue
		}
		e := map[string]any{s.Keys[0]: name}
		b.leaves(e, s, family, nil, "family "+name)
		families = append(families, e)
	}
	if len(families) > 0 {
		top[s.Name] = families
	}

	answers, err := b.queryList(ctx, q, queryNeighborsBgp, "")
	if err != nil {
		return nil, nil, err
	}
	s = bgpSchema.Root.Child("neighbor")
	if neighbors := b.bgpNeighbors(s, answers); len(neighbors) > 0 {
		top[s.Name] = neighbors
	}
	return b.tree(bgpSchema, top)
}

// bgpNeighbors returns the entries of the neighbours, sorted by address.
func (b *builder) bgpNeighbors(s *schema.Node, answers []object) []any {
	stats, family := s.Child("message-stats"), s.Child("family")
	var entries []map[string]any
	seen := map[string]bool{}
	for _, n := range answers {
		key := text(n[fieldNeighbor])
		where := s.Name
		if addr := text(n[fieldNeighborAddr]); key == "" && addr != "" {
			where += " " + addr
		}
		if !b.named(seen, key, where, fieldNeighbor) {
			continue
		}
		where = s.Name + " " + key
		e := map[string]any{s.Keys[0]: key}
		b.leaves(e, s, n, nil, where)
		if o := asObject(n[fieldStats]); o != nil {
			counters := map[string]any{}
			b.leaves(counters, stats, o, nil, where+" "+stats.Name)
			e[stats.Name] = counters
		} else if !isNull(n[fieldStats]) {
			b.skip(where + " " + stats.Name)
		}
		var families []any
		info := asObject(n[fieldFamilies])
		if info == nil && !isNull(n[fieldFamilies]) {
			b.skip(where + " " + family.Name)
		}
		for _, name := range slices.Sorted(maps.Keys(info)) {
			o := asObject(info[name])
			if o == nil {
				b.skip(where + " family " + name)
				continue
			}
			f := map[string]any{family.Keys[0]: name}
			b.leaves(f, family, o, nil, where+" family "+name)
			families = append(families, f)
		}
		if len(families) > 0 {
			e[family.Name] = families
		}
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], compareAddresses)
}
