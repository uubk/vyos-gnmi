package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const queryNeighborsLLDP = "ShowNeighborsLldp"

var lldpSchema = module("lldp", "LLDP neighbours of a VyOS router, as it reports them.",
	list("interface", "name", "Interfaces that have LLDP neighbours",
		list("neighbor", "name", "Neighbours, named by their system name; without one by their chassis id",
			leaf("age", schema.String),
			list("capability", "type", "",
				leaf("enabled", schema.Boolean)),
			leaf("chassis-descr", schema.String),
			leaf("chassis-id", schema.String),
			leaf("chassis-id-type", schema.String),
			leafList("mgmt-ip"),
			leaf("port-descr", schema.String),
			leaf("port-id", schema.String),
			leaf("port-id-type", schema.String),
			leaf("port-ttl", schema.String),
			leaf("rid", schema.String),
			leaf("via", schema.String),
		)))

func lldp() Area {
	return Area{Name: "lldp", Schema: lldpSchema, Every: 6, Read: readLLDP}
}

// asObjects reads raw as an object or a list of objects: lldpd writes one
// thing as an object and several as a list.
func asObjects(raw json.RawMessage) []object {
	var one object
	if json.Unmarshal(raw, &one) == nil && one != nil {
		return []object{one}
	}
	var many []object
	_ = json.Unmarshal(raw, &many)
	return many
}

// readLLDP reads the answer of VyOS 2026.11.26-0016-rolling: with one
// neighbour lldp.interface is an object keyed by interface, with several a
// list of objects with one key each. A list of neighbours below one
// interface name is read as well.
func readLLDP(ctx context.Context, q Querier, _ *data.Node) (*data.Node, []string, error) {
	raw, err := q.Query(ctx, queryNeighborsLLDP, "")
	if err != nil {
		return nil, nil, err
	}
	var answer struct {
		LLDP *struct {
			Interface json.RawMessage `json:"interface"`
		} `json:"lldp"`
	}
	if text := string(raw); json.Unmarshal(raw, &answer) != nil || text == "null" {
		return nil, nil, fmt.Errorf("%s: the answer is no object", queryNeighborsLLDP)
	}
	var b builder
	ifs := lldpSchema.Root.Child("interface")
	// The interfaces in the order they come first, with their neighbours.
	var names []string
	neighbours := map[string][]object{}
	if answer.LLDP != nil {
		for _, group := range asObjects(answer.LLDP.Interface) {
			// The members of an object have no order to keep: by name.
			for _, name := range slices.Sorted(maps.Keys(group)) {
				found := asObjects(group[name])
				if len(found) == 0 {
					continue
				}
				if name == "" {
					b.skip(ifs.Name + " without " + ifs.Keys[0])
					continue
				}
				if neighbours[name] == nil {
					names = append(names, name)
				}
				neighbours[name] = append(neighbours[name], found...)
			}
		}
	}
	top := map[string]any{}
	var entries []any
	for _, name := range names {
		entries = append(entries, map[string]any{"name": name, "neighbor": b.lldpNeighbours(name, neighbours[name])})
	}
	if len(entries) > 0 {
		top["interface"] = entries
	}
	return b.tree(lldpSchema, top)
}

// lldpNeighbours returns the entries of the neighbours of one interface.
// The key of a neighbour is its system name; without one its chassis id;
// without that unknown-<n>. A key taken gets -2, -3 and so on appended.
func (b *builder) lldpNeighbours(ifname string, neighbours []object) []any {
	s := lldpSchema.Root.Child("interface").Child("neighbor")
	var entries []any
	taken := map[string]bool{}
	unknown := 0
	for _, n := range neighbours {
		name, chassis := lldpChassis(n["chassis"])
		id := asObject(chassis["id"])
		if name == "" {
			name = text(id["value"])
		}
		if name == "" {
			unknown++
			name = "unknown-" + strconv.Itoa(unknown)
		}
		name = unique(taken, name)
		where := "interface " + ifname + " neighbor " + name

		e := map[string]any{s.Keys[0]: name}
		b.leaves(e, s, n, nil, where)
		port := asObject(n["port"])
		portID := asObject(port["id"])
		for _, f := range []struct {
			leaf  string
			from  object
			field string
		}{
			{"chassis-id-type", id, "type"},
			{"chassis-id", id, "value"},
			{"chassis-descr", chassis, "descr"},
			{"mgmt-ip", chassis, "mgmt_ip"},
			{"port-id-type", portID, "type"},
			{"port-id", portID, "value"},
			{"port-descr", port, "descr"},
			{"port-ttl", port, "ttl"},
		} {
			if raw, ok := f.from[f.field]; ok {
				b.set(e, s.Child(f.leaf), raw, where)
			}
		}
		if caps := b.lldpCapabilities(s.Child("capability"), asObjects(chassis["capability"]), where); len(caps) > 0 {
			e["capability"] = caps
		}
		entries = append(entries, e)
	}
	return entries
}

// lldpChassis returns the system name and the chassis of a neighbour.
// lldpd writes {NAME: {id, descr, …}}, and without a system name the
// chassis alone: {id, descr, …}.
func lldpChassis(raw json.RawMessage) (name string, chassis object) {
	found := asObjects(raw)
	if len(found) == 0 {
		return "", nil
	}
	c := found[0]
	if len(c) != 1 {
		return "", c
	}
	for key, v := range c {
		inner := asObject(v)
		if inner == nil {
			return "", c
		}
		if key == "id" && (isScalar(inner["type"]) || isScalar(inner["value"])) {
			// The chassis id of a chassis without a name.
			return "", c
		}
		return key, inner
	}
	return "", c
}

// isScalar reports whether raw is a JSON string, number or boolean.
func isScalar(raw json.RawMessage) bool {
	return len(raw) > 0 && raw[0] != '{' && raw[0] != '[' && string(raw) != "null"
}

func (b *builder) lldpCapabilities(s *schema.Node, caps []object, where string) []any {
	var entries []any
	seen := map[string]bool{}
	for _, c := range caps {
		typ := text(c[s.Keys[0]])
		if !b.named(seen, typ, where+" "+s.Name, s.Keys[0]) {
			continue
		}
		e := map[string]any{s.Keys[0]: typ}
		b.leaves(e, s, c, nil, where+" "+s.Name+" "+typ)
		entries = append(entries, e)
	}
	return entries
}
