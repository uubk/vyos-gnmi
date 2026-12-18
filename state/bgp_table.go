package state

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	queryBgp = "ShowBgp"

	leafPrefixesTotal = "prefixes-total"
	leafASPath        = "as-path"

	fieldRIBCount = "rib_count"
	fieldRouteKey = "route_key"
	fieldPeerID   = "peer_id"
	fieldASPath   = "path"
)

// bgpFamilies are the families of the summary whose table is read, with
// the arguments of ShowBgp for each. Other families are not served.
var bgpFamilies = map[string]string{
	"ipv4_unicast": "family: inet, family_modifier: unicast",
	"ipv6_unicast": "family: inet6, family_modifier: unicast",
}

var bgpTableSchema = module("bgp-table", "BGP table of the default VRF of a VyOS router, as it reports it.",
	list("family", "name", "Address families: ipv4_unicast, ipv6_unicast",
		leaf(leafPrefixesTotal, schema.Uint32),
		leaf(leafTableOmitted, schema.Boolean),
		list("prefix", "prefix", "Prefixes; absent when table-omitted is set",
			list("path", "peer", "Paths by the peer they come from, (unspec) for a network originated here; a further one of a peer has -2, -3 and so on appended",
				append(append(append(
					leaves(schema.Boolean, "valid", "bestpath", "multipath"),
					leaves(schema.String, "selection-reason", "path-from", "origin", leafASPath)...),
					leaves(schema.Uint32, "metric", "loc-prf", "weight")...),
					list("next-hop", "index", "Next hops by their position in the router's list, from 0",
						append(
							leaves(schema.String, "ip", "hostname", "afi", "scope"),
							leaves(schema.Boolean, "used", "link-local-only")...)...))...))))

// bgpTable is the area of the BGP table. The table of a family is read
// while it has at most o.MaxBGPPrefixes prefixes.
func bgpTable(o Options) Area {
	return Area{
		Name: "bgp-table", Schema: bgpTableSchema, Every: 3,
		Read: func(ctx context.Context, q Querier, _ *data.Node) (*data.Node, []string, error) {
			return readBGPTable(ctx, q, o.MaxBGPPrefixes)
		},
		Notes: func(tree *data.Node) []string {
			return omittedNotes(tree, o.MaxBGPPrefixes, func(family string) string {
				return "the BGP table of family " + family + " has more prefixes than the limit and is not read"
			})
		},
	}
}

// readBGPTable asks the summary for the families and their numbers of
// prefixes, then the table of each family. ShowBgp of VyOS
// 2026.11.26-0016-rolling has no limit and answers about 340 bytes a path.
func readBGPTable(ctx context.Context, q Querier, limit int) (*data.Node, []string, error) {
	summary, err := readBGPSummary(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var b builder
	s := bgpTableSchema.Root.Child("family")
	var families []any
	for _, name := range slices.Sorted(maps.Keys(summary)) {
		args, ok := bgpFamilies[name]
		if !ok {
			continue
		}
		family := asObject(summary[name])
		if family == nil {
			b.skip(s.Name + " " + name)
			continue
		}
		e, err := b.bgpFamily(ctx, q, s, name, args, family, limit)
		if err != nil {
			return nil, nil, err
		}
		families = append(families, e)
	}
	top := map[string]any{}
	if len(families) > 0 {
		top[s.Name] = families
	}
	return b.tree(bgpTableSchema, top)
}

// bgpFamily returns the entry of one family from its summary and, within
// the limit, its table.
func (b *builder) bgpFamily(ctx context.Context, q Querier, s *schema.Node, name, args string, summary object, limit int) (map[string]any, error) {
	where := "family " + name
	e := map[string]any{s.Keys[0]: name}
	b.leaves(e, s, summary, map[string]string{leafPrefixesTotal: fieldRIBCount}, where)
	total, ok := e[leafPrefixesTotal].(json.Number)
	if !ok {
		return nil, fmt.Errorf("%s: family %s has no number of prefixes", querySummaryBgp, name)
	}
	if overLimit(total, limit) {
		e[leafTableOmitted] = true
		return e, nil
	}

	table, err := b.queryList(ctx, q, queryBgp, args)
	if err != nil {
		return nil, err
	}
	prefix := s.Child("prefix")
	t := prefixTable{
		prefix: fieldRouteKey, candidate: fieldPeerID,
		rename:  map[string]string{leafASPath: fieldASPath},
		compare: compareAddresses,
	}
	if found := b.prefixes(prefix, prefix.Child("path"), t, table, where+" "+prefix.Name); len(found) > 0 {
		e[prefix.Name] = found
	}
	return e, nil
}
