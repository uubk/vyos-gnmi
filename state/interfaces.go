package state

import (
	"context"

	"github.com/uubk/gnxi-kit/schema"
	data "github.com/uubk/gnxi-kit/tree"
)

const (
	querySummaryInterfaces  = "ShowSummaryInterfaces"
	queryCountersInterfaces = "ShowCountersInterfaces"

	// fieldIfname names an interface in both answers.
	fieldIfname = "ifname"
)

var interfacesSchema = module("interfaces", "Status and counters of the interfaces of a VyOS router, as it reports them.",
	list("interface", "name", "Interfaces",
		leafList("address"),
		leaf("admin-state", schema.String),
		container("counters", leaves(schema.Counter64,
			"rx-bytes", "rx-dropped", "rx-over-errors", "rx-packets",
			"tx-bytes", "tx-carrier-errors", "tx-dropped", "tx-packets")...),
		leaf("description", schema.String),
		leaf("mac", schema.String),
		leaf("mtu", schema.Uint32),
		leaf("oper-state", schema.String),
		leaf("vrf", schema.String),
	))

// interfaceFields are the router's fields whose names differ from the leaf.
var interfaceFields = map[string]string{"address": "addr"}

func interfaces() Area {
	return Area{Name: "interfaces", Schema: interfacesSchema, Every: 1, Read: readInterfaces}
}

// readInterfaces joins the summary and the counters by interface name. An
// interface in one of the two only is served with what is there: first
// those of the summary in the router's order, then the others.
func readInterfaces(ctx context.Context, q Querier, _ *data.Node) (*data.Node, []string, error) {
	var b builder
	summary, err := b.queryList(ctx, q, querySummaryInterfaces, "")
	if err != nil {
		return nil, nil, err
	}
	counted, err := b.queryList(ctx, q, queryCountersInterfaces, "")
	if err != nil {
		return nil, nil, err
	}

	list := interfacesSchema.Root.Child("interface")
	counters := list.Child("counters")
	var entries []any
	byName := map[string]map[string]any{}
	seen := map[string]bool{}
	for _, o := range summary {
		name := text(o[fieldIfname])
		if !b.named(seen, name, list.Name, fieldIfname) {
			continue
		}
		e := map[string]any{list.Keys[0]: name}
		b.leaves(e, list, o, interfaceFields, list.Name+" "+name)
		byName[name] = e
		entries = append(entries, e)
	}
	seen = map[string]bool{}
	for _, o := range counted {
		name := text(o[fieldIfname])
		if !b.named(seen, name, counters.Name, fieldIfname) {
			continue
		}
		e := byName[name]
		if e == nil {
			e = map[string]any{list.Keys[0]: name}
			entries = append(entries, e)
		}
		c := map[string]any{}
		b.leaves(c, counters, o, nil, list.Name+" "+name+" "+counters.Name)
		e[counters.Name] = c
	}
	return b.tree(interfacesSchema, map[string]any{list.Name: entries})
}
