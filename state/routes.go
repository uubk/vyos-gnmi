package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	querySummaryRoute = "ShowSummaryRoute"
	queryRoute        = "ShowRoute"

	leafTableOmitted = "table-omitted"
	leafRoutesTotal  = "routes-total"
)

var routesSchema = module("routes", "Routing table of the default VRF of a VyOS router, as it reports it.",
	list("family", "name", "Address families: inet, inet6",
		leaf(leafRoutesTotal, schema.Uint32),
		leaf("routes-total-fib", schema.Uint32),
		leaf(leafTableOmitted, schema.Boolean),
		list("summary", "type", "Numbers of routes by where they come from",
			leaves(schema.Uint32, "rib", "fib", "fib-off-loaded", "fib-trapped")...),
		list("route", "prefix", "Prefixes; absent when table-omitted is set",
			list("entry", "protocol", "Candidate routes to the prefix by their protocol; a further one of a protocol has -2, -3 and so on appended",
				append(append(
					leaves(schema.Boolean, "selected", "dest-selected", "installed"),
					leaves(schema.Uint32, "distance", "metric", "tag", "table")...),
					leaf("vrf-name", schema.String),
					list("next-hop", "index", "Next hops by their position in the router's list, from 0",
						append(append(
							leaves(schema.String, "ip", "afi", "interface-name"),
							leaves(schema.Boolean, "active", "fib", "directly-connected", "blackhole", "unreachable", "recursive", "resolver")...),
							leaf("weight", schema.Uint32))...))...))))

// routes is the area of the routing table. The table of a family is read
// while it has at most o.MaxRoutes routes.
func routes(o Options) Area {
	return Area{
		Name: "routes", Schema: routesSchema, Every: 3,
		Read: func(ctx context.Context, q Querier, _ *data.Node) (*data.Node, []string, error) {
			return readRoutes(ctx, q, o.MaxRoutes)
		},
		Notes: func(tree *data.Node) []string {
			return omittedNotes(tree, o.MaxRoutes, func(family string) string {
				return "the routing table of family " + family + " has more routes than the limit and is not read"
			})
		},
	}
}

// readRoutes asks, for each family, the summary and then the table. The
// summary says how large the table is before it is asked for: ShowRoute of
// VyOS 2026.11.26-0016-rolling has no limit and answers 529 bytes a route.
func readRoutes(ctx context.Context, q Querier, limit int) (*data.Node, []string, error) {
	var b builder
	s := routesSchema.Root.Child("family")
	entries := make([]any, 0, len(families))
	for _, family := range families {
		e, err := b.routeFamily(ctx, q, s, family, limit)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, e)
	}
	return b.tree(routesSchema, map[string]any{s.Name: entries})
}

// routeFamily returns the entry of one family.
func (b *builder) routeFamily(ctx context.Context, q Querier, s *schema.Node, family string, limit int) (map[string]any, error) {
	args := "family: " + family
	e := map[string]any{s.Keys[0]: family}
	summary, err := queryObject(ctx, q, querySummaryRoute, args)
	if err != nil {
		return nil, err
	}
	if len(summary) == 0 {
		// A family without routes.
		if limit == 0 {
			e[leafTableOmitted] = true
		}
		return e, nil
	}
	where := "family " + family
	b.leaves(e, s, summary, nil, where)
	total, ok := e[leafRoutesTotal].(json.Number)
	if !ok {
		return nil, fmt.Errorf("%s: the answer has no number of routes", queryName(querySummaryRoute, args))
	}
	counts := s.Child("summary")
	if types := b.routeSummary(counts, summary["routes"], where+" "+counts.Name); len(types) > 0 {
		e[counts.Name] = types
	}
	if overLimit(total, limit) {
		e[leafTableOmitted] = true
		return e, nil
	}

	table, err := b.queryList(ctx, q, queryRoute, args)
	if err != nil {
		return nil, err
	}
	route := s.Child("route")
	entry := route.Child("entry")
	t := prefixTable{prefix: route.Keys[0], candidate: entry.Keys[0], compare: cmp.Compare[string]}
	if found := b.prefixes(route, entry, t, table, where+" "+route.Name); len(found) > 0 {
		e[route.Name] = found
	}
	return e, nil
}

// routeSummary returns the entries of the summary, sorted by type.
func (b *builder) routeSummary(s *schema.Node, raw json.RawMessage, where string) []any {
	if isNull(raw) {
		return nil
	}
	var counts []json.RawMessage
	if err := json.Unmarshal(raw, &counts); err != nil {
		b.skip(where)
		return nil
	}
	var entries []map[string]any
	seen := map[string]bool{}
	for i, raw := range counts {
		c := asObject(raw)
		if c == nil {
			b.skip(where + " entry " + strconv.Itoa(i))
			continue
		}
		typ := text(c[s.Keys[0]])
		if !b.named(seen, typ, where, s.Keys[0]) {
			continue
		}
		e := map[string]any{s.Keys[0]: typ}
		b.leaves(e, s, c, nil, where+" "+typ)
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], cmp.Compare[string])
}
