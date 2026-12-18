package state

import (
	"context"
	"maps"
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	queryNeighbor = "ShowNeighbor"
	// stateMissing is the state of a neighbour that was served and is in
	// none of the router's answers now.
	stateMissing = "MISSING"
)

// neighborStates are the states VyOS 2026.11.26-0016-rolling takes as
// argument; it wants one.
var neighborStates = []string{"reachable", "stale", "failed", "permanent"}

var neighborsSchema = module("neighbors", "ARP and IPv6 neighbours of a VyOS router, as it reports them.",
	list("interface", "name", "Interfaces that have neighbours",
		list("neighbor", "address", "Neighbours by their IP address",
			leaf("family", schema.String),
			leaf("lladdr", schema.String),
			leaf("router", schema.Boolean),
			leafList("state"),
		)))

func neighbors() Area {
	return Area{Name: "neighbors", Schema: neighborsSchema, Every: 3, Read: readNeighbors}
}

// neighbor is one neighbour while the answers are merged.
type neighbor struct {
	dev, dst string
	entry    map[string]any
	states   []any
}

// readNeighbors asks for each family and state in turn; an address in
// several answers is one entry with the states of all.
//
// The router has no query for the kernel's transient states (delay, probe,
// incomplete), so a live neighbour can be in no answer. One that was
// served and is in none is served once more, its state MISSING, and
// dropped when the next poll does not have it either.
func readNeighbors(ctx context.Context, q Querier, prev *data.Node) (*data.Node, []string, error) {
	var b builder
	s := neighborsSchema.Root.Child("interface").Child("neighbor")
	found := map[[2]string]*neighbor{}
	for _, family := range families {
		for _, state := range neighborStates {
			args := "family: " + family + ", state: " + state
			answers, err := b.queryList(ctx, q, queryNeighbor, args)
			if err != nil {
				return nil, nil, err
			}
			for _, o := range answers {
				dev, dst := text(o["dev"]), text(o["dst"])
				if dev == "" || dst == "" {
					b.skip("neighbor without dev or dst (" + args + ")")
					continue
				}
				where := "interface " + dev + " neighbor " + dst
				n := found[[2]string{dev, dst}]
				if n == nil {
					n = &neighbor{dev: dev, dst: dst, entry: map[string]any{s.Keys[0]: dst, "family": family}}
					found[[2]string{dev, dst}] = n
				}
				if _, has := n.entry["lladdr"]; !has {
					if raw, ok := o["lladdr"]; ok {
						b.set(n.entry, s.Child("lladdr"), raw, where)
					}
				}
				// iproute2 writes the flag as "router": null.
				if raw, ok := o["router"]; ok {
					n.entry["router"] = string(raw) != "false"
				}
				states := map[string]any{}
				b.set(states, s.Child("state"), o["state"], where)
				for _, st := range anyList(states["state"]) {
					if !slices.Contains(n.states, st) {
						n.states = append(n.states, st)
					}
				}
			}
		}
	}
	for _, n := range found {
		if len(n.states) > 0 {
			n.entry["state"] = n.states
		}
	}
	for _, n := range missing(prev, s) {
		if found[[2]string{n.dev, n.dst}] == nil {
			found[[2]string{n.dev, n.dst}] = n
		}
	}

	// Sorted by interface and address: the answers come in no order that
	// lasts from poll to poll.
	byDev := map[string][]*neighbor{}
	for _, n := range found {
		byDev[n.dev] = append(byDev[n.dev], n)
	}
	top := map[string]any{}
	var interfaces []any
	for _, dev := range slices.Sorted(maps.Keys(byDev)) {
		slices.SortFunc(byDev[dev], func(x, y *neighbor) int { return compareAddresses(x.dst, y.dst) })
		entries := make([]any, len(byDev[dev]))
		for i, n := range byDev[dev] {
			entries[i] = n.entry
		}
		interfaces = append(interfaces, map[string]any{"name": dev, "neighbor": entries})
	}
	if len(interfaces) > 0 {
		top["interface"] = interfaces
	}
	return b.tree(neighborsSchema, top)
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

// missing returns the neighbours of the tree before as they are served
// when the router no longer reports them: with the state MISSING. Those
// that were MISSING already are left out.
func missing(prev *data.Node, s *schema.Node) []*neighbor {
	if prev == nil {
		return nil
	}
	var out []*neighbor
	// The tree is the list of interfaces, each with its list of neighbours.
	for _, interfaces := range prev.Children() {
		for _, dev := range interfaces.Children() {
			for _, list := range dev.Children() {
				for _, e := range list.Children() {
					n := &neighbor{dev: dev.Keys()[dev.Schema().Keys[0]], dst: e.Keys()[e.Schema().Keys[0]], entry: map[string]any{s.Keys[0]: e.Keys()[e.Schema().Keys[0]], "state": []any{stateMissing}}}
					gone := false
					for _, l := range e.Children() {
						switch l.Schema().Name {
						case "state":
							gone = slices.Equal(l.Values(), []string{stateMissing})
						case "router":
							n.entry["router"] = l.Values()[0] == "true"
						default:
							n.entry[l.Schema().Name] = l.Values()[0]
						}
					}
					if !gone {
						out = append(out, n)
					}
				}
			}
		}
	}
	return out
}
