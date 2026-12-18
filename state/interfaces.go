package state

import (
	"context"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	querySummaryInterfaces  = "ShowSummaryInterfaces"
	queryCountersInterfaces = "ShowCountersInterfaces"
	queryKernelInterfaces   = "ShowKernelInterfaces"

	fieldIfname   = "ifname"
	leafIfIndex   = "if-index"
	leafLinkFlags = "link-flags"
	bridgePort    = "bridge-port"
	bridge        = "bridge"
	rxErrors      = "rx-errors"
	rxMulticast   = "rx-multicast-packets"
	txErrors      = "tx-errors"
	txCollisions  = "tx-collisions"
)

var interfacesSchema = module("interfaces", "Status and counters of the interfaces of a VyOS router, as it reports them.",
	list("interface", "name", "Interfaces",
		leafList("address"),
		leaf("admin-state", schema.String),
		container(bridgePort, leaf(bridge, schema.String), leaf("state", schema.String),
			leaf("priority", schema.Uint32), leaf("cost", schema.Uint32)),
		&schema.Node{Name: "counters", Kind: schema.Container,
			Help: "RX and TX errors, RX multicast packets and TX collisions are raw kernel totals. Other counters use the VyOS clear baseline.",
			Children: leaves(schema.Counter64,
				"rx-bytes", "rx-dropped", rxErrors, rxMulticast, "rx-over-errors", "rx-packets",
				"tx-bytes", "tx-carrier-errors", txCollisions, "tx-dropped", txErrors, "tx-packets")},
		leaf("description", schema.String),
		leaf(leafIfIndex, schema.Uint32),
		leafList(leafLinkFlags),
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
	results, err := q.QueryGroup(ctx, []string{querySummaryInterfaces, queryCountersInterfaces}, queryKernelInterfaces)
	if err != nil {
		return nil, nil, err
	}
	summary, err := b.resultList(querySummaryInterfaces, results[querySummaryInterfaces])
	if err != nil {
		return nil, nil, err
	}
	counted, err := b.resultList(queryCountersInterfaces, results[queryCountersInterfaces])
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
			byName[name] = e
			entries = append(entries, e)
		}
		c := map[string]any{}
		b.leaves(c, counters, o, nil, list.Name+" "+name+" "+counters.Name)
		e[counters.Name] = c
	}
	// Kernel-only interfaces are not part of the router's interface list.
	kernel, err := b.resultList(queryKernelInterfaces, results[queryKernelInterfaces])
	if err != nil {
		b.skip(queryKernelInterfaces)
	}
	seen = map[string]bool{}
	for _, o := range kernel {
		name := text(o[fieldIfname])
		if !b.named(seen, name, queryKernelInterfaces, fieldIfname) {
			continue
		}
		if e := byName[name]; e != nil {
			b.kernelInterface(e, list, o, list.Name+" "+name)
		}
	}
	return b.tree(interfacesSchema, map[string]any{list.Name: entries})
}

// ShowKernelInterfaces returns the detailed JSON of ip -j -d -s address show.
func (b *builder) kernelInterface(e map[string]any, list *schema.Node, o object, where string) {
	if raw := o["ifindex"]; raw != nil {
		b.set(e, list.Child(leafIfIndex), raw, where)
	}
	if raw := o["flags"]; raw != nil {
		b.set(e, list.Child(leafLinkFlags), raw, where)
	}
	link := asObject(o["linkinfo"])
	if text(link["info_slave_kind"]) == bridge {
		port := asObject(link["info_slave_data"])
		if port == nil {
			port = object{}
		}
		if master := o["master"]; master != nil {
			port[bridge] = master
		}
		b.part(e, list.Child(bridgePort), port, nil)
	}
	stats := asObject(o["stats64"])
	if stats == nil {
		return
	}
	rx, tx := asObject(stats["rx"]), asObject(stats["tx"])
	counters := list.Child("counters")
	c, _ := e[counters.Name].(map[string]any)
	if c == nil {
		c = map[string]any{}
	}
	for _, field := range []struct {
		leaf, key string
		src       object
	}{
		{rxErrors, "errors", rx}, {rxMulticast, "multicast", rx},
		{txCollisions, "collisions", tx}, {txErrors, "errors", tx},
	} {
		if raw := field.src[field.key]; raw != nil {
			b.set(c, counters.Child(field.leaf), raw, where+" "+counters.Name)
		}
	}
	if len(c) > 0 {
		e[counters.Name] = c
	}
}
