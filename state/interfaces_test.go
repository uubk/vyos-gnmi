package state

import (
	"context"
	"errors"
	"strings"
	"testing"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	summaryQuery  = "ShowSummaryInterfaces"
	countersQuery = "ShowCountersInterfaces"
	kernelQuery   = "ShowKernelInterfaces"
)

func interfaceRouter(t testing.TB) (*vyosfake.Router, *vyosapi.Client) {
	t.Helper()
	r := vyosfake.New(t, "test", `{}`)
	r.SetQuery(summaryQuery, "", recorded(t, "interfaces-summary.json", summaryQuery))
	r.SetQuery(countersQuery, "", recorded(t, "interfaces-counters.json", countersQuery))
	r.SetQuery(kernelQuery, "", `[{"ifname":"eth0","ifindex":3}]`)
	return r, vyosapi.New(r.URL, r.Key, r.Client())
}

func BenchmarkInterfacePoll(b *testing.B) {
	r, c := interfaceRouter(b)
	for b.Loop() {
		if _, _, err := readInterfaces(b.Context(), c, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(r.Queries())/float64(b.N), "POSTs/poll")
}

func TestInterfacePoll(t *testing.T) {
	for _, tc := range []struct {
		name    string
		posts   int
		index   string
		skipped []string
	}{
		{"all", 1, "3", nil},
		{"kernel error", 1, "", []string{kernelQuery}},
		{"validation error", 2, "", []string{kernelQuery}},
		{"document error", 2, "", []string{kernelQuery}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := interfaceRouter(t)
			switch tc.name {
			case "kernel error":
				r.SetQueryError(kernelQuery, "", "DataUnavailable", "missing")
			case "validation error":
				r.SetQueryStatus(kernelQuery, "", 400, "unknown field")
			case "document error":
				r.SetQueryStatus(kernelQuery, "", 500, "cannot encode result")
			}
			tree := readArea(t, interfaces(), c, nil, tc.skipped...)
			for path, want := range map[string]string{"if-index": tc.index, "oper-state": `"up"`, "counters/rx-bytes": "42324"} {
				elems := strings.Split("interface=eth0/"+path, "/")
				if got := value(t, tree, statePath(interfacesSchema, elems...)...); got != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
			if r.Queries() != tc.posts {
				t.Errorf("%d POSTs, want %d", r.Queries(), tc.posts)
			}
		})
	}
}

func TestInterfacePollRequired(t *testing.T) {
	for _, name := range []string{summaryQuery, countersQuery} {
		r, c := interfaceRouter(t)
		r.SetQueryError(name, "", "DataUnavailable", "missing")
		_, _, err := readInterfaces(t.Context(), c, nil)
		var qe *vyosapi.QueryError
		if !errors.As(err, &qe) || qe.Query != name || r.Queries() != 1 {
			t.Errorf("%s: %v after %d requests", name, err, r.Queries())
		}
	}
}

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
		set(kernelQuery, "", `[]`).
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
		set(kernelQuery, "", `[{"ifname":"eth2","ifindex":4},{"ifname":"eth0","ifindex":3},{"ifname":"pim6reg","ifindex":7},{"ifname":"eth1","ifindex":4294967296}]`).
		set(summaryQuery, "", `[{"ifname":"eth0","oper_state":"up"},{"ifname":"eth1","oper_state":"down"}]`).
		set(countersQuery, "", `[{"ifname":"eth1","rx_bytes":1},{"ifname":"eth2","rx_bytes":2}]`)
	tree := readArea(t, interfaces(), q, nil, "interface eth1 if-index")
	want := `{"interfaces-oper":{"interface":[` +
		`{"name":"eth0","if-index":3,"oper-state":"up"},` +
		`{"name":"eth1","counters":{"rx-bytes":1},"oper-state":"down"},` +
		`{"name":"eth2","counters":{"rx-bytes":2},"if-index":4}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestKernelCounters(t *testing.T) {
	q := (&stubQuerier{}).
		set(summaryQuery, "", `[{"ifname":"eth0"},{"ifname":"eth1","oper_state":"down"}]`).
		set(countersQuery, "", `[{"ifname":"eth0","rx_bytes":1,"rx_over_errors":2,"tx_carrier_errors":3}]`).
		set(kernelQuery, "", `[
			{"ifname":"eth1","ifindex":4,"stats64":{"rx":{"errors":0,"multicast":null},"tx":{"errors":-1}}},
			{"ifname":"eth0","ifindex":3,"stats64":{
				"rx":{"bytes":500,"over_errors":42,"errors":17,"multicast":18446744073709551615},
				"tx":{"carrier_errors":43,"errors":19,"collisions":7}}},
			{"ifname":"ghost","stats64":{"rx":{"errors":1}}}]`)
	tree := readArea(t, interfaces(), q, nil, "interface eth1 counters tx-errors")
	want := `{"interfaces-oper":{"interface":[` +
		`{"name":"eth0","counters":{"rx-bytes":1,"rx-errors":17,"rx-multicast-packets":18446744073709551615,"rx-over-errors":2,"tx-carrier-errors":3,"tx-collisions":7,"tx-errors":19},"if-index":3},` +
		`{"name":"eth1","counters":{"rx-errors":0},"if-index":4,"oper-state":"down"}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestKernelBridgePort(t *testing.T) {
	q := (&stubQuerier{}).
		set(summaryQuery, "", `[{"ifname":"eth0"},{"ifname":"eth1"},{"ifname":"eth2"}]`).
		set(countersQuery, "", `[]`).
		set(kernelQuery, "", `[
			{"ifname":"eth0","ifindex":3,"master":"br0","linkinfo":{"info_slave_kind":"bridge","info_slave_data":{"state":"blocking","priority":32,"cost":100}}},
			{"ifname":"eth2","flags":["UP","LOWER_UP"],"master":"br1","linkinfo":{"info_slave_kind":"bridge"}},
			{"ifname":"eth1","ifindex":4,"master":"bond0","linkinfo":{"info_slave_kind":"bond","info_slave_data":{"state":"active"}}}]`)
	tree := readArea(t, interfaces(), q, nil)
	want := `{"interfaces-oper":{"interface":[` +
		`{"name":"eth0","bridge-port":{"bridge":"br0","state":"blocking","priority":32,"cost":100},"if-index":3},` +
		`{"name":"eth1","if-index":4},` +
		`{"name":"eth2","bridge-port":{"bridge":"br1"},"link-flags":["UP","LOWER_UP"]}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestKernelQueryOptional(t *testing.T) {
	for _, q := range []*stubQuerier{
		(&stubQuerier{}).fail(kernelQuery, "", context.DeadlineExceeded),
		(&stubQuerier{}).set(kernelQuery, "", `{}`),
	} {
		q.set(summaryQuery, "", `[{"ifname":"lo","oper_state":"unknown"}]`).
			set(countersQuery, "", `[{"ifname":"lo","rx_bytes":1}]`)
		tree := readArea(t, interfaces(), q, nil, kernelQuery)
		if got := plain(tree); got != `{"interfaces-oper":{"interface":[{"name":"lo","counters":{"rx-bytes":1},"oper-state":"unknown"}]}}` {
			t.Errorf("tree %s", got)
		}
	}
}

func TestInterfacesOddValues(t *testing.T) {
	q := (&stubQuerier{}).
		set(kernelQuery, "", `[]`).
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
	q.set(kernelQuery, "", `[]`)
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
