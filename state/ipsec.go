package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	queryConnectionsIpsec = "ShowConnectionsIpsec"
	querySaIpsec          = "ShowSaIpsec"

	fieldConnectionName = "ike_connection_name"
	fieldUniqueID       = "uniqueid"
	fieldChildSAs       = "child_sas"
	// fieldEstablished and fieldInstalled are ages in seconds.
	fieldEstablished = "established"
	fieldInstalled   = "install_time"

	leafSAName        = "name"
	leafEstablishedAt = "established-at"
	leafInstalledAt   = "installed-at"
)

// connectionFields are the members of a connection whose names say more
// than the leaves'.
var connectionFields = map[string]string{"state": "ike_connection_state", "remote-address": "ike_remote_address"}

// saFields are the members of an SA that are named otherwise than the
// leaves. Its name is that of the object it is in, not a member.
var saFields = map[string]string{leafSAName: "", "remote-vip": "remote_vips"}

func proposal() *schema.Node {
	return container("proposal",
		leaf("cipher", schema.String), leaf("mode", schema.String), leaf("key-size", schema.Uint32),
		leaf("hash", schema.String), leaf("dh", schema.String))
}

// What an SA says about its rekeying, its lifetime and its last use is not
// in the model: it changes at every poll. Neither are the certificates of
// the peers. No query that answers key material is asked.
var ipsecSchema = module("ipsec", "IPsec of a VyOS router, as it reports it: the configured connections and the security associations.",
	list("connection", "name", "Configured connections; a remote-access profile has ra- before its name",
		leaf("state", schema.String), leafList("remote-address"), leaf("local-id", schema.String),
		leaf("remote-id", schema.String), leaf("version", schema.String), leaf("ppk", schema.String),
		proposal(),
		list("child", "name", "Tunnels of the connection",
			leaf("state", schema.String), leafList("local-ts"), leafList("remote-ts"),
			leaf("dpd-action", schema.String), leaf("close-action", schema.String),
			proposal())),
	list("sa", "unique-id", "IKE security associations by the number the router gives them; a rekeyed one has a new number",
		&schema.Node{Name: leafSAName, Kind: schema.Leaf, Help: "Name of the connection, in the lower case with _ the router's API writes it in"},
		leaf("version", schema.Uint32), leaf("state", schema.String), leaf("initiator", schema.Boolean),
		leaf("local-host", schema.String), leaf("local-port", schema.Uint32), leaf("local-id", schema.String),
		leaf("remote-host", schema.String), leaf("remote-port", schema.Uint32), leaf("remote-id", schema.String),
		leaf("remote-eap-id", schema.String), leafList("remote-vip"),
		leaf("nat-local", schema.Boolean), leaf("nat-remote", schema.Boolean), leaf("nat-fake", schema.Boolean), leaf("nat-any", schema.Boolean),
		leaf("initiator-spi", schema.String), leaf("responder-spi", schema.String),
		leaf("encr-alg", schema.String), leaf("encr-keysize", schema.Uint32), leaf("integ-alg", schema.String),
		leaf("prf-alg", schema.String), leaf("dh-group", schema.String),
		timeLeaf(leafEstablishedAt, "When the SA was established"),
		list("child-sa", "unique-id", "Child security associations by the number the router gives them",
			leaf("name", schema.String), leaf("reqid", schema.Uint32), leaf("state", schema.String),
			leaf("mode", schema.String), leaf("protocol", schema.String), leaf("encap", schema.Boolean),
			leaf("spi-in", schema.String), leaf("spi-out", schema.String),
			leaf("encr-alg", schema.String), leaf("encr-keysize", schema.Uint32), leaf("integ-alg", schema.String),
			leaf("dh-group", schema.String), leafList("local-ts"), leafList("remote-ts"),
			timeLeaf(leafInstalledAt, "When the child SA was installed"),
			container("counters", leaves(schema.Counter64, "bytes-in", "packets-in", "bytes-out", "packets-out")...))))

func ipsec(o Options) Area {
	return Area{
		Name: "ipsec", Schema: ipsecSchema, Every: 1,
		Read: func(ctx context.Context, q Querier, prev *data.Node) (*data.Node, []string, error) {
			return readIPsec(ctx, q, prev, o)
		},
	}
}

// readIPsec asks the connections and then the SAs. Both queries of VyOS
// 2026.11.26-0016-rolling answer UnconfiguredSubsystem without "vpn ipsec"
// and while the IPsec daemon does not run.
func readIPsec(ctx context.Context, q Querier, prev *data.Node, o Options) (*data.Node, []string, error) {
	var b builder
	top := map[string]any{}
	answers, err := b.queryList(ctx, q, queryConnectionsIpsec, "")
	if err != nil {
		return nil, nil, err
	}
	s := ipsecSchema.Root.Child("connection")
	if connections := b.ipsecConnections(s, answers); len(connections) > 0 {
		top[s.Name] = connections
	}

	raw, err := q.Query(ctx, querySaIpsec, "")
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", querySaIpsec, err)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, nil, fmt.Errorf("%s: the answer is no list", querySaIpsec)
	}
	s = ipsecSchema.Root.Child("sa")
	times := ages{now: o.now(), prev: prev, path: []data.Elem{{Name: ipsecSchema.Root.Name}}}
	if sas := b.ipsecSAs(s, entries, times); len(sas) > 0 {
		top[s.Name] = sas
	}
	return b.tree(ipsecSchema, top)
}

// ipsecConnections returns the entries of the connections, sorted by name.
func (b *builder) ipsecConnections(s *schema.Node, answers []object) []any {
	child := s.Child("child")
	var entries []map[string]any
	seen := map[string]bool{}
	for _, c := range answers {
		name := text(c[fieldConnectionName])
		if !b.named(seen, name, s.Name, s.Keys[0]) {
			continue
		}
		where := s.Name + " " + name
		e := map[string]any{s.Keys[0]: name}
		b.leaves(e, s, c, connectionFields, where)
		b.proposal(e, s, c["ike_proposal"], where)
		if children := b.ipsecChildren(child, c["children"], where+" "+child.Name); len(children) > 0 {
			e[child.Name] = children
		}
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], cmp.Compare[string])
}

// proposal sets the proposal of the connection or child s in e. The router
// gives {} while there is none.
func (b *builder) proposal(e map[string]any, s *schema.Node, raw json.RawMessage, where string) {
	p := s.Child("proposal")
	o := asObject(raw)
	if o == nil {
		if !isNull(raw) {
			b.skip(where + " " + p.Name)
		}
		return
	}
	members := map[string]any{}
	b.leaves(members, p, o, nil, where+" "+p.Name)
	if len(members) > 0 {
		e[p.Name] = members
	}
}

// ipsecChildren returns the entries of the children of a connection,
// sorted by name. The SA the router repeats in each is in the SA list.
func (b *builder) ipsecChildren(s *schema.Node, raw json.RawMessage, where string) []any {
	if isNull(raw) {
		return nil
	}
	var children []json.RawMessage
	if err := json.Unmarshal(raw, &children); err != nil {
		b.skip(where)
		return nil
	}
	var entries []map[string]any
	seen := map[string]bool{}
	for i, raw := range children {
		c := asObject(raw)
		if c == nil {
			b.skip(where + " entry " + strconv.Itoa(i))
			continue
		}
		name := text(c[s.Keys[0]])
		if !b.named(seen, name, where, s.Keys[0]) {
			continue
		}
		e := map[string]any{s.Keys[0]: name}
		b.leaves(e, s, c, nil, where+" "+name)
		b.proposal(e, s, c["esp_proposal"], where+" "+name)
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], cmp.Compare[string])
}

// flags returns src with the values of the boolean leaves of s as JSON
// booleans: vici writes them as the texts yes and no.
func flags(s *schema.Node, src object) object {
	out := make(object, len(src))
	for field, raw := range src {
		out[field] = raw
	}
	for _, c := range s.Children {
		if c.Kind != schema.Leaf || c.Type.Base != schema.Boolean {
			continue
		}
		field := strings.ReplaceAll(c.Name, "-", "_")
		switch text(src[field]) {
		case "yes":
			out[field] = json.RawMessage("true")
		case "no":
			out[field] = json.RawMessage("false")
		}
	}
	return out
}

// ipsecSAs returns the entries of the IKE SAs, sorted by their number. The
// router lists each as an object whose one member is named after the
// connection; the SAs of the sessions of a remote-access profile share the
// name.
func (b *builder) ipsecSAs(s *schema.Node, answers []json.RawMessage, times ages) []any {
	child := s.Child("child-sa")
	var entries []map[string]any
	seen := map[string]bool{}
	for i, raw := range answers {
		named := asObject(raw)
		var name string
		var sa object
		for name, raw = range named {
			sa = asObject(raw)
		}
		if len(named) != 1 || sa == nil {
			b.skip(querySaIpsec + " entry " + strconv.Itoa(i))
			continue
		}
		id := text(sa[fieldUniqueID])
		where := s.Name
		if id == "" {
			where += " " + name
		}
		if !b.named(seen, id, where, fieldUniqueID) {
			continue
		}
		where = s.Name + " " + id
		e := map[string]any{s.Keys[0]: id, leafSAName: name}
		b.leaves(e, s, flags(s, sa), saFields, where)
		at := times.below(s.Name, s.Keys[0], id)
		b.setTime(e, leafEstablishedAt, sa[fieldEstablished], at, where)
		if children := b.ipsecChildSAs(child, sa[fieldChildSAs], at, where+" "+child.Name); len(children) > 0 {
			e[child.Name] = children
		}
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], compareNumbers)
}

// ipsecChildSAs returns the entries of the child SAs of an SA, sorted by
// their number.
func (b *builder) ipsecChildSAs(s *schema.Node, raw json.RawMessage, times ages, where string) []any {
	if isNull(raw) {
		return nil
	}
	children := asObject(raw)
	if children == nil {
		b.skip(where)
		return nil
	}
	counters := s.Child("counters")
	var entries []map[string]any
	seen := map[string]bool{}
	for _, member := range slices.Sorted(maps.Keys(children)) {
		c := asObject(children[member])
		if c == nil {
			b.skip(where + " " + member)
			continue
		}
		id := text(c[fieldUniqueID])
		owner := where
		if id == "" {
			// Its own name is the tunnel's as configured.
			owner += " " + cmp.Or(text(c["name"]), member)
		}
		if !b.named(seen, id, owner, fieldUniqueID) {
			continue
		}
		where := where + " " + id
		e := map[string]any{s.Keys[0]: id}
		b.leaves(e, s, flags(s, c), nil, where)
		b.setTime(e, leafInstalledAt, c[fieldInstalled], times.below(s.Name, s.Keys[0], id), where)
		traffic := map[string]any{}
		b.leaves(traffic, counters, c, nil, where)
		if len(traffic) > 0 {
			e[counters.Name] = traffic
		}
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], compareNumbers)
}
