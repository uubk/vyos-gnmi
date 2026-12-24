package state

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// wireguardStub answers the interface query and wg0's summary.
func wireguardStub(summary string) *stubQuerier {
	return (&stubQuerier{}).
		set(querySummaryInterfaces, wireguardArgs, statetest.WireGuardInterfaces).
		shows(wireguardShow("wg0"), summary)
}

func wgPeer(name string, rest ...string) []string {
	return append([]string{"interface=wg0", "peer=" + name}, rest...)
}

func TestWireGuard(t *testing.T) {
	tree := readArea(t, wireguard(Options{clock: fixedClock(systemStart)}), wireguardStub(statetest.WireGuardSummary), nil)
	golden(t, tree, "wireguard.gnmi.json")
	num := func(n int64) string { return strconv.FormatInt(n, 10) }
	const mib, kib = 1 << 20, 1 << 10
	checkValues(t, tree, []leafWant{
		{statePath(wireguardSchema, "interface=wg0", "public-key"), `"` + statetest.WireGuardKey + `"`},
		{statePath(wireguardSchema, "interface=wg0", "listen-port"), `51820`},
		{statePath(wireguardSchema, "interface=wg0", "peers-omitted"), ``},
		{statePath(wireguardSchema, wgPeer("laptop", "public-key")...), `"AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="`},
		{statePath(wireguardSchema, wgPeer("laptop", "latest-handshake")...), num(systemStart - 65)},
		{statePath(wireguardSchema, wgPeer("laptop", "endpoint-address")...), `"198.51.100.7"`},
		{statePath(wireguardSchema, wgPeer("laptop", "endpoint-port")...), `40123`},
		{statePath(wireguardSchema, wgPeer("laptop", "allowed-ips")...), `["10.0.0.2/32","fd00::2/128"]`},
		{statePath(wireguardSchema, wgPeer("laptop", "rx-bytes")...), num(3 * mib)},
		{statePath(wireguardSchema, wgPeer("laptop", "tx-bytes")...), `532`},
		{statePath(wireguardSchema, wgPeer("laptop", "persistent-keepalive")...), `25`},
		{statePath(wireguardSchema, wgPeer("phone", "latest-handshake")...), num(systemStart - 86400 - 2*3600)},
		{statePath(wireguardSchema, wgPeer("phone", "endpoint-address")...), `"2001:db8::7"`},
		{statePath(wireguardSchema, wgPeer("phone", "endpoint-port")...), `51820`},
		{statePath(wireguardSchema, wgPeer("phone", "rx-bytes")...), num(kib)},
		{statePath(wireguardSchema, wgPeer("phone", "tx-bytes")...), `1`},
		{statePath(wireguardSchema, wgPeer("phone", "persistent-keepalive")...), ``},
		// Never a handshake: no time, no endpoint, and no transfer printed.
		{statePath(wireguardSchema, wgPeer("tablet", "latest-handshake")...), ``},
		{statePath(wireguardSchema, wgPeer("tablet", "endpoint-address")...), ``},
		{statePath(wireguardSchema, wgPeer("tablet", "rx-bytes")...), `0`},
		{statePath(wireguardSchema, wgPeer("tablet", "tx-bytes")...), `0`},
		{statePath(wireguardSchema, wgPeer("tablet", "allowed-ips")...), `["10.0.0.4/32"]`},
	})
	if strings.Contains(plain(tree), "hidden") || strings.Contains(plain(tree), "NAC") {
		t.Errorf("the tree holds more than the peers: %s", plain(tree))
	}
	if notes := wireguard(Options{}).Notes(tree); len(notes) > 0 {
		t.Errorf("notes %q", notes)
	}
}

// A handshake whose age moves by a second keeps its time; a new one moves it.
func TestWireGuardHandshakeStable(t *testing.T) {
	area := func(clock int64) Area { return wireguard(Options{clock: fixedClock(clock)}) }
	at := statePath(wireguardSchema, wgPeer("laptop", "latest-handshake")...)
	prev := readArea(t, area(systemStart), wireguardStub(statetest.WireGuardSummary), nil)
	later := strings.Replace(statetest.WireGuardSummary, "0:01:05", "0:01:15", 1)
	next := readArea(t, area(systemStart+11), wireguardStub(later), prev)
	if got, want := value(t, next, at...), strconv.FormatInt(systemStart-65, 10); got != want {
		t.Errorf("held handshake = %s, want %s", got, want)
	}
	renewed := strings.Replace(statetest.WireGuardSummary, "0:01:05", "0:00:03", 1)
	next = readArea(t, area(systemStart+11), wireguardStub(renewed), prev)
	if got, want := value(t, next, at...), strconv.FormatInt(systemStart+8, 10); got != want {
		t.Errorf("new handshake = %s, want %s", got, want)
	}
}

// A value the router prints in another form is left out alone.
func TestWireGuardMisfits(t *testing.T) {
	const where = "interface wg0 peer laptop "
	cases := []struct{ old, new, skipped string }{
		{"latest handshake: 0:01:05", "latest handshake: -1 day, 23:59:00", where + "latest-handshake"},
		{"endpoint: 198.51.100.7:40123", "endpoint: vpn.example.net:40123", where + "endpoint"},
		{"transfer: 3 MB received", "transfer: 3.5 MB received", where + "transfer"},
		// 16384 PiB is 2^64 bytes.
		{"transfer: 3 MB received", "transfer: 16384 PB received", where + "transfer"},
		{"persistent keepalive: every 25 seconds", "persistent keepalive: every second", where + "persistent-keepalive"},
		{"listening port: 51820", "listening port: off", "interface wg0 listen-port"},
	}
	for _, c := range cases {
		summary := strings.Replace(statetest.WireGuardSummary, c.old, c.new, 1)
		tree := readArea(t, wireguard(Options{clock: fixedClock(systemStart)}), wireguardStub(summary), nil, c.skipped)
		if got := value(t, tree, statePath(wireguardSchema, wgPeer("laptop", "public-key")...)...); got == "" {
			t.Errorf("%s: the peer is gone", c.new)
		}
	}
}

// An interface whose peers cannot be read is served with peers-omitted
// and said once.
func TestWireGuardPeersOmitted(t *testing.T) {
	refused := &vyosapi.Error{Status: http.StatusBadRequest, Message: "WireGuard interface wg0 is not configured!"}
	for name, q := range map[string]*stubQuerier{
		"refused":     (&stubQuerier{}).set(querySummaryInterfaces, wireguardArgs, statetest.WireGuardInterfaces).failShow(wireguardShow("wg0"), refused),
		"other text":  wireguardStub("WireGuard interface wg0 is not configured!\n"),
		"other first": wireguardStub(strings.Replace(statetest.WireGuardSummary, "interface: wg0", "interface: wg1", 1)),
	} {
		tree := readArea(t, wireguard(Options{}), q, nil)
		if got := value(t, tree, statePath(wireguardSchema, "interface=wg0", "peers-omitted")...); got != `true` {
			t.Errorf("%s: peers-omitted = %s", name, got)
		}
		if got := value(t, tree, statePath(wireguardSchema, wgPeer("laptop", "public-key")...)...); got != "" {
			t.Errorf("%s: peer served: %s", name, got)
		}
		want := []string{"the router does not list the peers of WireGuard interface wg0"}
		if notes := wireguard(Options{}).Notes(tree); len(notes) != 1 || notes[0] != want[0] {
			t.Errorf("%s: notes %q, want %q", name, notes, want)
		}
	}
}

func TestWireGuardFailures(t *testing.T) {
	_, _, err := wireguard(Options{}).Read(context.Background(), (&stubQuerier{}).set(querySummaryInterfaces, wireguardArgs, `[]`), nil)
	if !errors.Is(err, errUnconfigured) {
		t.Errorf("without interfaces: %v, want not configured", err)
	}
	down := &vyosapi.Error{Status: http.StatusBadGateway, Message: "Bad Gateway"}
	q := (&stubQuerier{}).set(querySummaryInterfaces, wireguardArgs, statetest.WireGuardInterfaces).failShow(wireguardShow("wg0"), down)
	if _, _, err := wireguard(Options{}).Read(context.Background(), q, nil); !errors.Is(err, down) {
		t.Errorf("show fails: %v, want %v", err, down)
	}
}
