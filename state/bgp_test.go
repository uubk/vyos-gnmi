package state

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	bgpSummaryQuery   = "ShowSummaryBgp"
	bgpNeighborsQuery = "ShowNeighborsBgp"
)

// The made-up answers.
const (
	bgpDown      = statetest.BGPDown
	bgpUp        = statetest.BGPUp
	bgpNoKey     = statetest.BGPNoKey
	bgpAgain     = statetest.BGPAgain
	bgpNeighbors = `[` + bgpDown + `,` + bgpUp + `,` + bgpNoKey + `,` + bgpAgain + `]`
)

// bgpSummary has a member that is no family.
var bgpSummary = strings.TrimSuffix(statetest.BGPSummary, `}`) + `,"odd":7}`

// bgpSkipped is what bgpSummary and bgpNeighbors have skipped.
var bgpSkipped = []string{"family odd", "neighbor 192.0.2.3 without neighbor", "neighbor 192.0.2.2 (again)"}

func bgpStub(summary, neighbors string) *stubQuerier {
	return (&stubQuerier{}).set(bgpSummaryQuery, "", summary).set(bgpNeighborsQuery, "", neighbors)
}

func TestBGPLab(t *testing.T) {
	tree := readArea(t, bgp(), bgpStub(recorded(t, "bgp-summary.json", bgpSummaryQuery), recorded(t, "bgp-neighbors.json", bgpNeighborsQuery)), nil)
	golden(t, tree, "bgp.gnmi.json")
	checkValues(t, tree, []leafWant{
		{statePath(bgpSchema, "neighbor=10.99.0.2", "bgp-state"), `"Established"`},
		{statePath(bgpSchema, "neighbor=10.99.0.3", "bgp-state"), `"Active"`},
		{statePath(bgpSchema, "neighbor=fd00:99::2", "family=ipv6_unicast", "accepted-prefix-counter"), `1`},
		{statePath(bgpSchema, "neighbor=fd00:99::2", "family=ipv4_unicast", "accepted-prefix-counter"), ``},
		{statePath(bgpSchema, "family=ipv4_unicast", "as"), `65001`},
		{statePath(bgpSchema, "family=ipv6_unicast", "peer-count"), `1`},
	})
}

func TestBGPShape(t *testing.T) {
	tree := readArea(t, bgp(), bgpStub(bgpSummary, bgpNeighbors), nil, bgpSkipped...)
	checkValues(t, tree, []leafWant{
		{statePath(bgpSchema, "family=ipv4_unicast", "as"), `64496`},
		{statePath(bgpSchema, "family=ipv4_unicast", "failed-peers"), `1`},
		{statePath(bgpSchema, "family=ipv4_unicast", "router-id"), `"192.0.2.1"`},
		{statePath(bgpSchema, "neighbor=192.0.2.2", "bgp-state"), `"Established"`},
		{statePath(bgpSchema, "neighbor=192.0.2.2", "nbr-external-link"), `true`},
		{statePath(bgpSchema, "neighbor=192.0.2.2", "bgp-timer-up-established-epoch"), `1795000000`},
		{statePath(bgpSchema, "neighbor=192.0.2.2", "message-stats", "updates-recv"), `18446744073709551615`},
		{statePath(bgpSchema, "neighbor=192.0.2.2", "family=ipv4_unicast", "accepted-prefix-counter"), `2`},
		{statePath(bgpSchema, "neighbor=2001:db8::2", "bgp-state"), `"Active"`},
		{statePath(bgpSchema, "neighbor=2001:db8::2", "nbr-external-link"), ``},
		{statePath(bgpSchema, "neighbor=2001:db8::2", "message-stats", "depth-inq"), `0`},
	})
	text := plain(tree)
	for _, left := range []string{`"peers"`, "table-version", "bgp-timer-up-msec", "bgp-timer-up-string",
		"bgp-timer-last-read", "estimated-rtt", "update-group-id", "neighbor-capabilities", "rib-memory", "Idle"} {
		if strings.Contains(text, left) {
			t.Errorf("%s is served: %s", left, text)
		}
	}
	if a, b := strings.Index(text, `"192.0.2.2"`), strings.Index(text, `"2001:db8::2"`); a < 0 || a > b {
		t.Errorf("order of the neighbours: %s", text)
	}
}

func TestBGPOrder(t *testing.T) {
	want := readArea(t, bgp(), bgpStub(bgpSummary, bgpNeighbors), nil, bgpSkipped...)
	summary := `{"odd":7,"ipv6_unicast":{"as":64496},` + strings.TrimPrefix(bgpSummary, `{`)
	summary = strings.Replace(summary, `,"odd":7}`, `}`, 1)
	other := readArea(t, bgp(), bgpStub(summary, bgpNeighbors), nil, bgpSkipped...)
	if a, b := strings.Index(plain(other), `"ipv4_unicast"`), strings.Index(plain(other), `"ipv6_unicast"`); a < 0 || a > b {
		t.Errorf("order of the families: %s", plain(other))
	}
	got := readArea(t, bgp(), bgpStub(bgpSummary, `[`+bgpNoKey+`,`+bgpUp+`,`+bgpDown+`,`+bgpAgain+`]`), nil, bgpSkipped...)
	if plain(got) != plain(want) {
		t.Errorf("got  %s\nwant %s", plain(got), plain(want))
	}
}

func TestBGPUnconfigured(t *testing.T) {
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"empty summary", bgpStub(`{}`, `[]`)},
		// Both records are results, as the router answered them.
		{"lab router without BGP", bgpStub(recorded(t, "bgp-summary-unconfigured.json", bgpSummaryQuery), recorded(t, "bgp-neighbors-unconfigured.json", bgpNeighborsQuery))},
	} {
		_, _, err := bgp().Read(context.Background(), c.q, nil)
		if !errors.Is(err, errUnconfigured) || !reflect.DeepEqual(c.q.calls, []string{"ShowSummaryBgp()"}) {
			t.Errorf("%s: err = %v after %q", c.name, err, c.q.calls)
		}
	}
	refused := &vyosapi.QueryError{Query: bgpSummaryQuery, Name: "UnconfiguredSubsystem", Unconfigured: true}
	_, _, err := bgp().Read(context.Background(), bgpStub(`{}`, `[]`).fail(bgpSummaryQuery, "", refused), nil)
	var qe *vyosapi.QueryError
	if !errors.As(err, &qe) || qe != refused {
		t.Errorf("a refused summary: err = %v", err)
	}
}

func TestBGPBadAnswers(t *testing.T) {
	down := errors.New("router down")
	for _, c := range []struct {
		name string
		q    *stubQuerier
		want string
		is   error
	}{
		{"summary is a list", bgpStub(`[]`, bgpNeighbors), "ShowSummaryBgp", nil},
		{"summary is null", bgpStub(`null`, bgpNeighbors), "ShowSummaryBgp", nil},
		{"neighbours are an object", bgpStub(bgpSummary, `{}`), "ShowNeighborsBgp", nil},
		{"neighbours fail", bgpStub(bgpSummary, bgpNeighbors).fail(bgpNeighborsQuery, "", down), bgpNeighborsQuery, down},
	} {
		_, _, err := bgp().Read(context.Background(), c.q, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) || c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestBGPOddMembers(t *testing.T) {
	neighbors := `["x",{"neighbor":"eth1","remote_as":"many","message_stats":7,"address_family_info":{"ipv4_unicast":3,"ipv6_unicast":{"accepted_prefix_counter":-1}}},{"neighbor":"192.0.2.9","hostname":null,"message_stats":null,"address_family_info":null},{"remote_as":1}]`
	want := []string{
		"family ipv4_unicast as",
		"ShowNeighborsBgp entry 0",
		"neighbor eth1 remote-as",
		"neighbor eth1 message-stats",
		"neighbor eth1 family ipv4_unicast",
		"neighbor eth1 family ipv6_unicast accepted-prefix-counter",
		"neighbor without neighbor",
	}
	tree := readArea(t, bgp(), bgpStub(`{"ipv4_unicast":{"as":"x","peer_count":1}}`, neighbors), nil, want...)
	// A neighbour that is no address comes after those that are.
	if got, want := plain(tree), `{"bgp-oper":{"family":[{"name":"ipv4_unicast","peer-count":1}],"neighbor":[{"address":"192.0.2.9"},{"address":"eth1","family":[{"name":"ipv6_unicast"}]}]}}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
