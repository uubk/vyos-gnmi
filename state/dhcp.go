package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	queryPoolsDhcp  = "ShowServerPoolStatisticsDhcp"
	queryLeasesDhcp = "ShowServerLeasesDhcp"
	queryStaticDhcp = "ShowServerStaticMappingsDhcp"

	// leaseArgs asks for the leases in every state. The origin is required;
	// VyOS 2026.11.26-0016-rolling calls every lease local.
	leaseArgs = ", state: all, origin: local"

	leafLeasesOmitted = "leases-omitted"

	// noValue is what the router writes for a lease without a host name or
	// a MAC address.
	noValue = "-"
)

// leaseTimes are the leaves of a lease the router gives as seconds since
// the epoch with a fraction.
var leaseTimes = []string{"start", "end", "last_communication"}

// A lease's remaining time is not in the model: it changes at every poll,
// and end says the same.
var dhcpSchema = module("dhcp", "DHCP server of the default VRF of a VyOS router, as it reports it.",
	list("family", "name", "Address families with a DHCP server: inet, inet6",
		&schema.Node{Name: leafLeasesOmitted, Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean},
			Help: "Set when the router lists its leases neither as data nor as text; the lease list is then absent"},
		list("pool", "name", "Pools, which the configuration calls shared networks",
			append(leaves(schema.Uint64, "size", "leases", "available"), leaf("use-percentage", schema.Uint32))...),
		list("lease", "ip", "Leases by their address; a delegated prefix by the prefix",
			append(
				leaves(schema.String, "state", "pool", "domain", "origin", "hostname", "mac", "duid", "type"),
				leaves(schema.Uint64, "start", "end", "last-communication")...)...),
		list("static-mapping", "name", "Static mappings by their name; a further one of the name in another subnet has -2, -3 and so on appended",
			append(
				leaves(schema.String, "pool", "subnet", "ip", "mac", "duid"),
				leafList("ip-addresses"), leafList("prefixes"))...)))

func dhcp(o Options) Area {
	return Area{
		Name: "dhcp", Schema: dhcpSchema, Every: 3,
		Read: func(ctx context.Context, q Querier, prev *data.Node) (*data.Node, []string, error) {
			return readDHCP(ctx, q, prev, o)
		},
		Notes: func(tree *data.Node) []string {
			return entryNotes(tree, leafLeasesOmitted, func(family string) string {
				return "the router fails to list the DHCP leases of family " + family
			})
		},
	}
}

// readDHCP reads each family that has a server. The pool statistics say
// whether it has: they answer UnconfiguredSubsystem without one.
func readDHCP(ctx context.Context, q Querier, prev *data.Node, o Options) (*data.Node, []string, error) {
	var b builder
	s := dhcpSchema.Root.Child("family")
	var entries []any
	for _, family := range families {
		times := ages{prev: prev, path: []data.Elem{{Name: dhcpSchema.Root.Name}, {Name: s.Name, Keys: map[string]string{s.Keys[0]: family}}}}
		e, err := b.dhcpFamily(ctx, q, s, family, o, times)
		var qe *vyosapi.QueryError
		if e == nil && errors.As(err, &qe) && qe.Unconfigured {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("dhcp (%s): %w", family, err)
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return nil, nil, fmt.Errorf("dhcp: %w", errUnconfigured)
	}
	return b.tree(dhcpSchema, map[string]any{s.Name: entries})
}

// dhcpFamily returns the entry of one family; nil with the error of the
// pool statistics when they cannot be read.
func (b *builder) dhcpFamily(ctx context.Context, q Querier, s *schema.Node, family string, o Options, times ages) (map[string]any, error) {
	args := "family: " + family
	where := s.Name + " " + family
	e := map[string]any{s.Keys[0]: family}
	answers, err := b.queryList(ctx, q, queryPoolsDhcp, args)
	if err != nil {
		return nil, err
	}
	pool := s.Child("pool")
	if pools := b.dhcpPools(pool, answers, where+" "+pool.Name); len(pools) > 0 {
		e[pool.Name] = pools
	}

	lease := s.Child("lease")
	answers, err = b.queryList(ctx, q, queryLeasesDhcp, args+leaseArgs)
	var apiErr *vyosapi.Error
	switch {
	case errors.As(err, &apiErr) && apiErr.Status == http.StatusInternalServerError:
		// What VyOS 2026.11.26-0016-rolling answers when it has a lease to
		// list. The command that prints them is asked instead.
		times.now = o.now()
		shown, listed, err := b.shownLeases(ctx, q, family, times, where+" "+lease.Name)
		switch {
		case err != nil:
			return e, err
		case !listed:
			e[leafLeasesOmitted] = true
		default:
			if leases := b.dhcpLeases(lease, shown, where+" "+lease.Name); len(leases) > 0 {
				e[lease.Name] = leases
			}
		}
	case err != nil:
		return e, after(err)
	default:
		if leases := b.dhcpLeases(lease, answers, where+" "+lease.Name); len(leases) > 0 {
			e[lease.Name] = leases
		}
	}

	answers, err = b.queryList(ctx, q, queryStaticDhcp, args)
	if err != nil {
		return e, after(err)
	}
	static := s.Child("static-mapping")
	if mappings := b.dhcpStatic(static, answers, where+" "+static.Name); len(mappings) > 0 {
		e[static.Name] = mappings
	}
	return e, nil
}

// after is the failure of a query that follows the pool statistics. The
// family has a server, so not even "not configured" is that any more: the
// read fails and the data of the poll before stays.
func after(err error) error {
	var qe *vyosapi.QueryError
	if errors.As(err, &qe) && qe.Unconfigured {
		return fmt.Errorf("%v", err) //nolint:errorlint // kept from being taken for a family without a server
	}
	return err
}

// dhcpPools returns the entries of the pools, sorted by name.
func (b *builder) dhcpPools(s *schema.Node, answers []object, where string) []any {
	var entries []map[string]any
	seen := map[string]bool{}
	for _, p := range answers {
		name := text(p["pool"])
		if !b.named(seen, name, where, s.Keys[0]) {
			continue
		}
		e := map[string]any{s.Keys[0]: name}
		b.leaves(e, s, p, nil, where+" "+name)
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], cmp.Compare[string])
}

// dhcpLeases returns the entries of the leases, sorted by address, the
// delegated prefixes after the addresses.
func (b *builder) dhcpLeases(s *schema.Node, answers []object, where string) []any {
	var entries []map[string]any
	seen := map[string]bool{}
	for _, l := range answers {
		ip := text(l[s.Keys[0]])
		if !b.named(seen, ip, where, s.Keys[0]) {
			continue
		}
		for field, raw := range l {
			if text(raw) == noValue {
				delete(l, field)
			}
		}
		for _, field := range leaseTimes {
			if raw, ok := l[field]; ok {
				l[field] = wholeSeconds(raw)
			}
		}
		e := map[string]any{s.Keys[0]: ip}
		b.leaves(e, s, l, nil, where+" "+ip)
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], compareLeases)
}

// wholeSeconds is a time of the router without its fraction; what is no
// time is returned as it is.
func wholeSeconds(raw json.RawMessage) json.RawMessage {
	seconds, err := strconv.ParseFloat(scalarText(raw), 64)
	// Beyond 2^63 a float is no whole number of seconds any more.
	if err != nil || !(seconds >= 0 && seconds < 1<<63) {
		return raw
	}
	return json.RawMessage(strconv.FormatUint(uint64(seconds), 10))
}

// compareLeases orders addresses before prefixes, each by value.
func compareLeases(x, y string) int {
	_, errX := netip.ParseAddr(x)
	_, errY := netip.ParseAddr(y)
	if errX == nil || errY == nil {
		return compareAddresses(x, y)
	}
	return comparePrefixes(x, y)
}

// dhcpStatic returns the entries of the static mappings, sorted by name.
// The router names a mapping in its hostname member; the name is one of a
// subnet, so a family can have it more than once.
func (b *builder) dhcpStatic(s *schema.Node, answers []object, where string) []any {
	var entries []map[string]any
	taken := map[string]bool{}
	for _, m := range answers {
		name := text(m["hostname"])
		if name == "" {
			b.skip(where + " without " + s.Keys[0])
			continue
		}
		key := unique(taken, name)
		e := map[string]any{s.Keys[0]: key}
		b.leaves(e, s, m, nil, where+" "+key)
		entries = append(entries, e)
	}
	return sortedBy(entries, s.Keys[0], cmp.Compare[string])
}
