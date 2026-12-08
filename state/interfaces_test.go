package state

import (
	"context"
	"errors"
	"strings"
	"testing"

	data "github.com/uubk/gnxi-kit/tree"
)

const (
	summaryQuery  = "ShowSummaryInterfaces"
	countersQuery = "ShowCountersInterfaces"
)

// value returns the plain JSON at the path, "" when it holds no data.
func value(t *testing.T, tree *data.Node, elems ...data.Elem) string {
	t.Helper()
	p, err := data.Resolve(tree.Schema(), elems)
	if err != nil {
		t.Fatal(err)
	}
	n, ok := data.Lookup(tree, p)
	if !ok {
		return ""
	}
	return string(data.JSON(n, false))
}

func TestInterfaces(t *testing.T) {
	q := (&stubQuerier{}).
		set(summaryQuery, "", recorded(t, "interfaces-summary.json", summaryQuery)).
		set(countersQuery, "", recorded(t, "interfaces-counters.json", countersQuery))
	tree := readArea(t, interfaces(), q, nil)
	golden(t, tree, "interfaces.gnmi.json")
	for leaf, want := range map[string]string{
		"oper-state": `"up"`,
		"mtu":        `1500`,
		"address":    `["10.0.2.15/24"]`,
		"mac":        `"52:54:00:01:00:00"`,
	} {
		if got := value(t, tree, statePath(interfacesSchema, "interface=eth0", leaf)...); got != want {
			t.Errorf("eth0 %s = %s, want %s", leaf, got, want)
		}
	}
	if got := value(t, tree, statePath(interfacesSchema, "interface=eth0", "counters", "rx-bytes")...); got == "" || got == "0" {
		t.Errorf("eth0 counters/rx-bytes = %q", got)
	}
	for _, absent := range []string{"vrf", "description"} {
		if got := value(t, tree, statePath(interfacesSchema, "interface=eth0", absent)...); got != "" {
			t.Errorf("eth0 %s = %s, want no leaf", absent, got)
		}
	}
}

func TestInterfacesDisagree(t *testing.T) {
	q := (&stubQuerier{}).
		set(summaryQuery, "", `[{"ifname":"eth0","oper_state":"up"},{"ifname":"eth1","oper_state":"down"}]`).
		set(countersQuery, "", `[{"ifname":"eth1","rx_bytes":1},{"ifname":"eth2","rx_bytes":2}]`)
	tree := readArea(t, interfaces(), q, nil)
	want := `{"interfaces-oper":{"interface":[` +
		`{"name":"eth0","oper-state":"up"},` +
		`{"name":"eth1","counters":{"rx-bytes":1},"oper-state":"down"},` +
		`{"name":"eth2","counters":{"rx-bytes":2}}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestInterfacesOddValues(t *testing.T) {
	q := (&stubQuerier{}).
		set(summaryQuery, "", `[
			{"ifname":"eth0","oper_state":"up","admin_state":"up","addr":[],"description":"","mtu":"x","vrf":null,"speed":"10G"},
			{"ifname":"eth1","mtu":9000,"vrf":"red","description":"uplink","addr":["192.0.2.1/24","2001:db8::1/64"]},
			{"oper_state":"up"},
			{"ifname":"eth1","mtu":1500}]`).
		set(countersQuery, "", `[{"ifname":"eth0","rx_bytes":18446744073709551615,"tx_bytes":-1,"rx_packets":1.5,"tx_packets":"7","rx_dropped":null}]`)
	wantSkipped := []string{
		"interface eth0 mtu",
		"interface without ifname",
		"interface eth1 (again)",
		"interface eth0 counters rx-packets",
		"interface eth0 counters tx-bytes",
	}
	tree := readArea(t, interfaces(), q, nil, wantSkipped...)
	want := `{"interfaces-oper":{"interface":[` +
		`{"name":"eth0","admin-state":"up","counters":{"rx-bytes":18446744073709551615,"tx-packets":7},"oper-state":"up"},` +
		`{"name":"eth1","address":["192.0.2.1/24","2001:db8::1/64"],"description":"uplink","mtu":9000,"vrf":"red"}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// An entry of an answer that is no object is left out and named, in every
// area alike.
func TestOddEntries(t *testing.T) {
	q := (&stubQuerier{}).set(summaryQuery, "", `[7,{"ifname":"eth0","mtu":1500}]`).set(countersQuery, "", `[null]`)
	tree := readArea(t, interfaces(), q, nil, summaryQuery+" entry 0", countersQuery+" entry 0")
	if got := plain(tree); got != `{"interfaces-oper":{"interface":[{"name":"eth0","mtu":1500}]}}` {
		t.Errorf("tree %s", got)
	}
	readArea(t, neighbors(), neighborStub(map[string]string{"inet stale": `["x"]`}), nil, "ShowNeighbor(family: inet, state: stale) entry 0")
}

func TestInterfacesErrors(t *testing.T) {
	_, _, err := interfaces().Read(context.Background(), (&stubQuerier{}).set(summaryQuery, "", `{"eth0":{}}`).set(countersQuery, "", `[]`), nil)
	if err == nil || !strings.Contains(err.Error(), summaryQuery) {
		t.Errorf("summary that is no list: %v", err)
	}
	_, _, err = interfaces().Read(context.Background(), (&stubQuerier{}).set(summaryQuery, "", `[]`).set(countersQuery, "", `"x"`), nil)
	if err == nil || !strings.Contains(err.Error(), countersQuery) {
		t.Errorf("counters that are no list: %v", err)
	}
	down := errors.New("router down")
	_, _, err = interfaces().Read(context.Background(), (&stubQuerier{}).set(summaryQuery, "", `[]`).fail(countersQuery, "", down), nil)
	if !errors.Is(err, down) {
		t.Errorf("query error: %v", err)
	}
}
