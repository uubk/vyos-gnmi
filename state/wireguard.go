package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// The peers of an interface are read from the text of the op-mode command
// "show interfaces wireguard <name> summary": VyOS 2026.11.26-0016-rolling
// has no query for them (interfaces_wireguard.py is no standardized
// op-mode script). Which interfaces there are, the query of the interface
// summary tells.

const (
	// wireguardArgs asks the interface summary for WireGuard interfaces
	// alone.
	wireguardArgs = `intf_type: "wireguard"`

	leafPeersOmitted    = "peers-omitted"
	leafHandshake       = "latest-handshake"
	leafEndpointAddress = "endpoint-address"
	leafEndpointPort    = "endpoint-port"
	leafAllowedIPs      = "allowed-ips"
	leafRxBytes         = "rx-bytes"
	leafTxBytes         = "tx-bytes"
	leafKeepalive       = "persistent-keepalive"
	leafPublicKey       = "public-key"
	leafListenPort      = "listen-port"
)

var wireguardSchema = module("wireguard", "WireGuard interfaces of a VyOS router and their peers, as it reports them.",
	list("interface", "name", "WireGuard interfaces",
		&schema.Node{Name: leafPeersOmitted, Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean},
			Help: "Set when the router does not list the interface's peers in the form read; the peer list is then absent"},
		leaf(leafPublicKey, schema.String),
		leaf(leafListenPort, schema.Uint32),
		list("peer", "name", "Peers by their name in the configuration, those the interface has in the kernel",
			leaf(leafPublicKey, schema.String),
			timeLeaf(leafHandshake, "The latest handshake, absent before the first"),
			leaf(leafEndpointAddress, schema.String),
			leaf(leafEndpointPort, schema.Uint32),
			leafList(leafAllowedIPs),
			&schema.Node{Name: leafRxBytes, Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64},
				Help: "Bytes received from the peer, rounded down to a whole KiB, MiB, GiB, TiB or PiB as the router prints them; exact below 1 KiB"},
			&schema.Node{Name: leafTxBytes, Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64},
				Help: "Bytes sent to the peer, rounded down as rx-bytes"},
			&schema.Node{Name: leafKeepalive, Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32},
				Help: "Interval of keepalives, in seconds; absent when off"},
		)))

func wireguard(o Options) Area {
	return Area{
		Name: "wireguard", Schema: wireguardSchema, Every: 3,
		Read: func(ctx context.Context, q Querier, prev *data.Node) (*data.Node, []string, error) {
			return readWireGuard(ctx, q, prev, o)
		},
		Notes: func(tree *data.Node) []string {
			return entryNotes(tree, leafPeersOmitted, func(name string) string {
				return "the router does not list the peers of WireGuard interface " + name
			})
		},
	}
}

// wireguardShow is the command that prints the interface and its peers.
func wireguardShow(name string) []string { return []string{"interfaces", "wireguard", name, "summary"} }

func readWireGuard(ctx context.Context, q Querier, prev *data.Node, o Options) (*data.Node, []string, error) {
	var b builder
	answers, err := b.queryList(ctx, q, querySummaryInterfaces, wireguardArgs)
	if err != nil {
		return nil, nil, err
	}
	s := wireguardSchema.Root.Child("interface")
	var entries []map[string]any
	seen := map[string]bool{}
	for _, o := range answers {
		name := text(o[fieldIfname])
		if b.named(seen, name, s.Name, fieldIfname) {
			entries = append(entries, map[string]any{s.Keys[0]: name})
		}
	}
	if len(entries) == 0 {
		return nil, nil, fmt.Errorf("wireguard: %w", errUnconfigured)
	}
	now := o.now()
	for _, e := range entries {
		name := e[s.Keys[0]].(string)
		printed, err := q.Show(ctx, wireguardShow(name))
		var apiErr *vyosapi.Error
		switch {
		case errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest:
			// The command fails for an interface the configuration does
			// not have (yet).
			e[leafPeersOmitted] = true
			continue
		case err != nil:
			return nil, nil, fmt.Errorf("wireguard %s: %w", name, err)
		}
		times := ages{now: now, prev: prev, path: []data.Elem{{Name: wireguardSchema.Root.Name}, {Name: s.Name, Keys: map[string]string{s.Keys[0]: name}}}}
		if !b.wireguardSummary(e, s, name, printed, times) {
			e[leafPeersOmitted] = true
		}
	}
	return b.tree(wireguardSchema, map[string]any{s.Name: sortedBy(entries, s.Keys[0], cmp.Compare[string])})
}

// summaryLine is a line of the summary: its indent, and its label and
// value, which ": " parts.
type summaryLine struct {
	indent       int
	label, value string
}

func summaryLines(printed string) []summaryLine {
	var lines []summaryLine
	for _, l := range strings.Split(printed, "\n") {
		rest := strings.TrimLeft(l, " ")
		if label, value, ok := strings.Cut(rest, ": "); ok {
			lines = append(lines, summaryLine{len(l) - len(rest), label, value})
		}
	}
	return lines
}

// wireguardSummary sets in e the interface and its peers as the summary
// prints them, as interfaces_wireguard.py of VyOS 2026.11.26-0016-rolling
// writes it. ok is false when the text does not begin as that of the
// interface.
func (b *builder) wireguardSummary(e map[string]any, s *schema.Node, name, printed string, times ages) (ok bool) {
	lines := summaryLines(printed)
	if len(lines) == 0 || lines[0] != (summaryLine{0, "interface", name}) {
		return false
	}
	where := s.Name + " " + name
	peerSchema := s.Child("peer")
	var peers []map[string]any
	var peer map[string]any
	peerWhere := ""
	seen := map[string]bool{}
	transferred := map[string]bool{}
	for _, l := range lines[1:] {
		switch {
		case l.indent == 2 && l.label == "peer":
			peer = nil
			if b.named(seen, l.value, where+" "+peerSchema.Name, "name") {
				peer = map[string]any{peerSchema.Keys[0]: l.value}
				peerWhere = where + " " + peerSchema.Name + " " + l.value
				peers = append(peers, peer)
			}
		case l.indent == 2:
			b.wireguardInterfaceLine(e, s, l, where)
		case l.indent == 4 && peer != nil:
			if l.label == "transfer" {
				transferred[peer[peerSchema.Keys[0]].(string)] = true
			}
			b.wireguardPeerLine(peer, peerSchema, l, times.below(peerSchema.Name, peerSchema.Keys[0], peer[peerSchema.Keys[0]].(string)), peerWhere)
		}
	}
	for _, p := range peers {
		// The router prints the transfer only when one way is not 0.
		if !transferred[p[peerSchema.Keys[0]].(string)] {
			p[leafRxBytes], p[leafTxBytes] = json.Number("0"), json.Number("0")
		}
	}
	if len(peers) > 0 {
		e[peerSchema.Name] = sortedBy(peers, peerSchema.Keys[0], cmp.Compare[string])
	}
	return true
}

func (b *builder) wireguardInterfaceLine(e map[string]any, s *schema.Node, l summaryLine, where string) {
	switch l.label {
	case "public key":
		b.setText(e, s.Child(leafPublicKey), l.value, where)
	case "listening port":
		b.setText(e, s.Child(leafListenPort), l.value, where)
	}
}

var (
	// A transfer as hurry.filesize's alternative system writes it: the
	// whole number of the largest unit not above the bytes.
	transferText  = regexp.MustCompile(`^([0-9]+) (bytes?|KB|MB|GB|TB|PB) received, ([0-9]+) (bytes?|KB|MB|GB|TB|PB) sent$`)
	keepaliveText = regexp.MustCompile(`^every ([0-9]+) seconds$`)
)

// transferUnits are the units of a transfer, as powers of 1024.
var transferUnits = map[string]uint{"byte": 0, "bytes": 0, "KB": 1, "MB": 2, "GB": 3, "TB": 4, "PB": 5}

func (b *builder) wireguardPeerLine(p map[string]any, s *schema.Node, l summaryLine, times ages, where string) {
	switch l.label {
	case "public key":
		b.setText(p, s.Child(leafPublicKey), l.value, where)
	case "latest handshake":
		age, ok := span(l.value)
		if !ok {
			b.skip(where + " " + leafHandshake)
			return
		}
		p[leafHandshake] = json.Number(strconv.FormatInt(times.at(leafHandshake, age), 10))
	case "endpoint":
		ap, err := netip.ParseAddrPort(l.value)
		if err != nil {
			b.skip(where + " endpoint")
			return
		}
		p[leafEndpointAddress] = ap.Addr().String()
		p[leafEndpointPort] = json.Number(strconv.Itoa(int(ap.Port())))
	case "allowed ips":
		p[leafAllowedIPs] = strings.Split(l.value, ", ")
	case "transfer":
		m := transferText.FindStringSubmatch(l.value)
		rx, okRx := transferBytes(m, 1)
		tx, okTx := transferBytes(m, 3)
		if !okRx || !okTx {
			b.skip(where + " transfer")
			return
		}
		p[leafRxBytes], p[leafTxBytes] = json.Number(strconv.FormatUint(rx, 10)), json.Number(strconv.FormatUint(tx, 10))
	case "persistent keepalive":
		m := keepaliveText.FindStringSubmatch(l.value)
		if m == nil {
			b.skip(where + " " + leafKeepalive)
			return
		}
		b.setText(p, s.Child(leafKeepalive), m[1], where)
	}
}

// transferBytes is the amount at m[i] in the unit at m[i+1], in bytes.
func transferBytes(m []string, i int) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(m[i], 10, 64)
	if err != nil {
		return 0, false
	}
	hi, lo := bits.Mul64(n, 1<<(10*transferUnits[m[i+1]]))
	return lo, hi == 0
}

// setText sets the leaf c in dst to a value the router prints as text.
func (b *builder) setText(dst map[string]any, c *schema.Node, value, where string) {
	raw, err := json.Marshal(value)
	if err != nil {
		b.skip(where + " " + c.Name)
		return
	}
	b.set(dst, c, raw, where)
}
