// Package state reads the operational state of a router: areas, each a
// module of read-only data with a function that turns the router's
// answers to GraphQL queries into a tree of it, and a poller that keeps
// one area current.
package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// Querier asks the router without changing it.
type Querier interface {
	// Query runs a GraphQL query operation.
	Query(ctx context.Context, name, args string) (json.RawMessage, error)
	QueryGroup(ctx context.Context, required []string, optional string) (map[string]json.RawMessage, error)
	// Show runs an op-mode show command and returns what it prints. It is
	// for what a query of this build fails to answer, nothing else.
	Show(ctx context.Context, path []string) (string, error)
}

// Area is one kind of operational state.
type Area struct {
	// Name for logs, like "interfaces".
	Name   string
	Schema *schema.Schema
	// Every is how many base intervals lie between two polls.
	Every int
	// Read asks the router and returns the area's tree. prev is the tree
	// of the poll before, nil when there is none. skipped names values
	// that did not fit the model and were left out.
	Read func(ctx context.Context, q Querier, prev *data.Node) (tree *data.Node, skipped []string, err error)
	// Notes, when set, names conditions of a tree worth one log line each,
	// in the same words for as long as a condition lasts.
	Notes func(tree *data.Node) []string
}

// errUnconfigured is what a Read returns when the router does not run what
// the area is about.
var errUnconfigured = errors.New("not configured")

// Options are what the areas are told.
type Options struct {
	// MaxRoutes is the most routes of one address family whose table is
	// read.
	MaxRoutes int
	// MaxBGPPrefixes is the most prefixes of one address family whose BGP
	// table is read.
	MaxBGPPrefixes int
	// clock is the clock; nil means time.Now.
	clock func() time.Time
}

func (o Options) now() time.Time {
	if o.clock == nil {
		return time.Now()
	}
	return o.clock()
}

// Areas returns the areas, in the order their models are served.
func Areas(o Options) []Area {
	return []Area{interfaces(), neighbors(), lldp(), routes(o), bgp(), system(o), ipsec(o), dhcp(o), bgpTable(o), wireguard(o)}
}

// families are the address families as the router's queries name them.
var families = []string{"inet", "inet6"}

// revision is the revision of the state modules.
const revision = "2026-11-28"

// module returns the schema of the state module vyos-<area>-oper, whose top
// container <area>-oper holds children.
func module(area, description string, children ...*schema.Node) *schema.Schema {
	top := area + "-oper"
	return (&schema.Schema{
		Module:      "vyos-" + top,
		Namespace:   "urn:uubk:vyos-" + top,
		Prefix:      top,
		Description: description,
		Revision:    revision,
		State:       true,
		Root:        &schema.Node{Name: top, Kind: schema.Container, Children: children},
	}).Bind()
}

func list(name, key, help string, children ...*schema.Node) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.List, Keys: []string{key}, Help: help, Children: append([]*schema.Node{leaf(key, schema.String)}, children...)}
}

func container(name string, children ...*schema.Node) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.Container, Children: children}
}

func leaf(name string, base schema.Base) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.Leaf, Type: schema.Type{Base: base}}
}

// timeLeaf is a leaf of a time that the router gives as an age.
func timeLeaf(name, help string) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint64},
		Help: help + ", in seconds since the epoch, by the gateway's clock"}
}

func leaves(base schema.Base, names ...string) []*schema.Node {
	out := make([]*schema.Node, len(names))
	for i, name := range names {
		out[i] = leaf(name, base)
	}
	return out
}

func leafList(name string) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.LeafList, Type: schema.Type{Base: schema.String}}
}

// object is a JSON object of the router's answer.
type object = map[string]json.RawMessage

// isNull reports whether raw is absent or null.
func isNull(raw json.RawMessage) bool { return raw == nil || string(raw) == "null" }

// asObject reads raw as an object, nil when it is none.
func asObject(raw json.RawMessage) object {
	var o object
	_ = json.Unmarshal(raw, &o)
	return o
}

// text reads raw as a string; "" when it is none.
func text(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// scalarText is raw as text: a string's value, anything else as written.
func scalarText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return string(raw)
	}
	return s
}

// queryName names a query with its arguments in errors and skipped values.
func queryName(query, args string) string {
	if args == "" {
		return query
	}
	return query + "(" + args + ")"
}

// queryObject asks a query whose answer is an object.
func queryObject(ctx context.Context, q Querier, query, args string) (object, error) {
	name := queryName(query, args)
	raw, err := q.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	o := asObject(raw)
	if o == nil {
		return nil, fmt.Errorf("%s: the answer is no object", name)
	}
	return o, nil
}

// builder collects an area's document in the model's JSON, and what was
// left out of it.
type builder struct {
	skipped []string
}

func (b *builder) skip(what string) { b.skipped = append(b.skipped, what) }

// named reports whether key names an entry of the list where that is not
// in seen, and adds it. A key that is empty, field being the router's
// member for it, or seen before is skipped.
func (b *builder) named(seen map[string]bool, key, where, field string) bool {
	switch {
	case key == "":
		b.skip(where + " without " + field)
		return false
	case seen[key]:
		b.skip(where + " " + key + " (again)")
		return false
	}
	seen[key] = true
	return true
}

// unique returns key, or when it is taken key with -2, -3 and so on
// appended, whichever is free first, and takes it.
func unique(taken map[string]bool, key string) string {
	k := key
	for i := 2; taken[k]; i++ {
		k = key + "-" + strconv.Itoa(i)
	}
	taken[k] = true
	return k
}

// queryList asks a query whose answer is a list of objects. An entry that
// is no object is left out and named by its position.
func (b *builder) queryList(ctx context.Context, q Querier, query, args string) ([]object, error) {
	name := queryName(query, args)
	raw, err := q.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return b.resultList(name, raw)
}

func (b *builder) resultList(name string, raw json.RawMessage) ([]object, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("%s: the answer is no list", name)
	}
	out := make([]object, 0, len(entries))
	for i, e := range entries {
		o := asObject(e)
		if o == nil {
			b.skip(name + " entry " + strconv.Itoa(i))
			continue
		}
		out = append(out, o)
	}
	return out, nil
}

// leaves sets in dst the leaves and leaf-lists of s that src has. The
// field of a leaf is its name with "_" for "-", or what rename gives.
// where names the place for skipped values.
func (b *builder) leaves(dst map[string]any, s *schema.Node, src object, rename map[string]string, where string) {
	for _, c := range s.Children[len(s.Keys):] {
		if c.Kind != schema.Leaf && c.Kind != schema.LeafList {
			continue
		}
		field, ok := rename[c.Name]
		if !ok {
			field = strings.ReplaceAll(c.Name, "-", "_")
		}
		raw, ok := src[field]
		if !ok {
			continue
		}
		b.set(dst, c, raw, where)
	}
}

// set sets the leaf or leaf-list c in dst to the router's value raw.
func (b *builder) set(dst map[string]any, c *schema.Node, raw json.RawMessage, where string) {
	v, fits := leafValue(c, raw)
	switch {
	case !fits:
		b.skip(where + " " + c.Name)
	case v != nil:
		dst[c.Name] = v
	}
}

// leafValue is the router's value raw as the model's JSON for the leaf or
// leaf-list c: nil for null and for an empty string or list, which give no
// leaf. fits is false when the value is not of the type.
func leafValue(c *schema.Node, raw json.RawMessage) (v any, fits bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return nil, false
	}
	if x == nil {
		return nil, true
	}
	if c.Kind == schema.LeafList {
		items, ok := x.([]any)
		if !ok {
			// One value alone is written without a list.
			items = []any{x}
		}
		var out []any
		for _, item := range items {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		if len(out) == 0 {
			return nil, true
		}
		return out, true
	}
	switch c.Type.Base {
	case schema.Boolean:
		b, ok := x.(bool)
		return b, ok
	case schema.Uint32, schema.Counter64, schema.Uint64, schema.Decimal:
		var digits string
		switch n := x.(type) {
		case json.Number:
			digits = n.String()
		case string:
			digits = n
		default:
			return nil, false
		}
		canonical, err := c.Type.Canonical(digits)
		if err != nil {
			return nil, false
		}
		return json.Number(canonical), true
	}
	// A string leaf takes any scalar as its text.
	switch s := x.(type) {
	case string:
		if s == "" {
			return nil, true
		}
		return s, true
	case json.Number:
		return s.String(), true
	case bool:
		return strconv.FormatBool(s), true
	}
	return nil, false
}

// tree builds the tree of the area from the members of its top container.
func (b *builder) tree(s *schema.Schema, top map[string]any) (*data.Node, []string, error) {
	raw, err := json.Marshal(map[string]any{s.Root.Name: top})
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.Module, err)
	}
	tree, err := data.Build(s.Root, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", s.Module, err)
	}
	return tree, b.skipped, nil
}

// overLimit reports whether a table of total entries is not read: a limit
// of 0 reads none, and a total that is no int is beyond any limit.
func overLimit(total json.Number, limit int) bool {
	n, err := strconv.Atoi(total.String())
	return err != nil || limit == 0 || n > limit
}

// omittedNotes names, in the words of note, the families of the tree whose
// table is omitted. A limit of 0 reads no table by choice and gives none.
func omittedNotes(tree *data.Node, limit int, note func(family string) string) []string {
	if limit == 0 {
		return nil
	}
	return entryNotes(tree, leafTableOmitted, note)
}

// entryNotes names, in the words of note, the entries of the area's lists
// that have the leaf.
func entryNotes(tree *data.Node, leaf string, note func(key string) string) []string {
	var notes []string
	for _, list := range tree.Children() {
		for _, e := range list.Children() {
			for _, l := range e.Children() {
				if l.Schema().Name == leaf {
					notes = append(notes, note(e.Keys()[e.Schema().Keys[0]]))
				}
			}
		}
	}
	return notes
}

// fieldNextHops holds the next hops of a route or path.
const fieldNextHops = "nexthops"

// prefixTable is a table the router lists as one object per prefix and
// candidate: a route of a protocol, or a path from a peer.
type prefixTable struct {
	// prefix and candidate are the members that name the prefix and the
	// candidate.
	prefix, candidate string
	// rename is that of builder.leaves for a candidate.
	rename map[string]string
	// compare orders the candidates of a prefix by their keys.
	compare func(x, y string) int
}

// prefixes returns the entries of the list s of prefixes, sorted by
// prefix, each with its candidates in the list c. A further candidate of
// one name has -2, -3 and so on appended, in the router's order.
func (b *builder) prefixes(s, c *schema.Node, t prefixTable, table []object, where string) []any {
	hop := c.Child("next-hop")
	type prefix struct {
		entries []map[string]any
		taken   map[string]bool
	}
	found := map[string]*prefix{}
	for _, o := range table {
		name, candidate := text(o[t.prefix]), text(o[t.candidate])
		switch {
		case name == "":
			b.skip(where + " without " + t.prefix)
			continue
		case candidate == "":
			b.skip(where + " " + name + " " + c.Name + " without " + t.candidate)
			continue
		}
		p := found[name]
		if p == nil {
			p = &prefix{taken: map[string]bool{}}
			found[name] = p
		}
		key := unique(p.taken, candidate)
		where := where + " " + name + " " + c.Name + " " + key
		e := map[string]any{c.Keys[0]: key}
		b.leaves(e, c, o, t.rename, where)
		if hops := b.nextHops(hop, o[fieldNextHops], where+" "+hop.Name); len(hops) > 0 {
			e[hop.Name] = hops
		}
		p.entries = append(p.entries, e)
	}
	entries := make([]map[string]any, 0, len(found))
	for name, p := range found {
		entries = append(entries, map[string]any{s.Keys[0]: name, c.Name: sortedBy(p.entries, c.Keys[0], t.compare)})
	}
	return sortedBy(entries, s.Keys[0], comparePrefixes)
}

// nextHops returns the entries of the next hops of a candidate, keyed by
// their position.
func (b *builder) nextHops(s *schema.Node, raw json.RawMessage, where string) []any {
	if isNull(raw) {
		return nil
	}
	var hops []json.RawMessage
	if err := json.Unmarshal(raw, &hops); err != nil {
		b.skip(where)
		return nil
	}
	var entries []any
	for i, h := range hops {
		index := strconv.Itoa(i)
		hop := asObject(h)
		if hop == nil {
			b.skip(where + " " + index)
			continue
		}
		e := map[string]any{s.Keys[0]: index}
		b.leaves(e, s, hop, nil, where+" "+index)
		entries = append(entries, e)
	}
	return entries
}
