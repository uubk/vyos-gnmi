package state

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	ipsecConnections = statetest.IPsecConnections
	ipsecSAs         = statetest.IPsecSAs
)

func ipsecStub(connections, sas string) *stubQuerier {
	return (&stubQuerier{}).set(queryConnectionsIpsec, "", connections).set(querySaIpsec, "", sas)
}

func TestIPsecLab(t *testing.T) {
	q := ipsecStub(recorded(t, "ipsec-connections.json", queryConnectionsIpsec), recorded(t, "ipsec-sas.json", querySaIpsec))
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), q, nil)
	golden(t, tree, "ipsec.gnmi.json")
	if doc := plain(tree); strings.Contains(doc, "MII") || strings.Contains(doc, "cert") {
		t.Errorf("the tree holds a certificate: %s", doc)
	}
}

func TestIPsec(t *testing.T) {
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(ipsecConnections, ipsecSAs), nil)
	checkValues(t, tree, []leafWant{
		{statePath(ipsecSchema, "connection=SITE-B", "state"), `"up"`},
		{statePath(ipsecSchema, "connection=SITE-B", "remote-address"), `["198.51.100.2"]`},
		{statePath(ipsecSchema, "connection=SITE-B", "local-id"), `"198.51.100.1"`},
		{statePath(ipsecSchema, "connection=SITE-B", "version"), `"IKEv2"`},
		{statePath(ipsecSchema, "connection=SITE-B", "ppk"), `"none/no"`},
		{statePath(ipsecSchema, "connection=SITE-B", "proposal", "key-size"), `256`},
		{statePath(ipsecSchema, "connection=SITE-B", "proposal", "dh"), `"MODP_2048"`},
		{statePath(ipsecSchema, "connection=SITE-B", "child=SITE-B-tunnel-1", "state"), `"up"`},
		{statePath(ipsecSchema, "connection=SITE-B", "child=SITE-B-tunnel-1", "local-ts"), `["192.0.2.0/25"]`},
		{statePath(ipsecSchema, "connection=SITE-B", "child=SITE-B-tunnel-1", "dpd-action"), `"start"`},
		{statePath(ipsecSchema, "connection=SITE-B", "child=SITE-B-tunnel-1", "proposal", "cipher"), `"AES"`},
		// Without PFS the router gives null.
		{statePath(ipsecSchema, "connection=SITE-B", "child=SITE-B-tunnel-1", "proposal", "dh"), ``},
		{statePath(ipsecSchema, "connection=DEAD", "state"), `"down"`},
		{statePath(ipsecSchema, "connection=DEAD", "proposal"), ``},
		{statePath(ipsecSchema, "connection=DEAD", "child=DEAD-tunnel-1", "proposal"), ``},
		{statePath(ipsecSchema, "connection=ra-USERS", "remote-id"), ``},
		{statePath(ipsecSchema, "sa=10", "name"), `"site_b"`},
		{statePath(ipsecSchema, "sa=10", "version"), `2`},
		{statePath(ipsecSchema, "sa=10", "state"), `"ESTABLISHED"`},
		{statePath(ipsecSchema, "sa=10", "initiator"), `true`},
		{statePath(ipsecSchema, "sa=10", "nat-remote"), `true`},
		{statePath(ipsecSchema, "sa=10", "nat-local"), ``},
		{statePath(ipsecSchema, "sa=10", "remote-host"), `"198.51.100.2"`},
		{statePath(ipsecSchema, "sa=10", "remote-port"), `4500`},
		{statePath(ipsecSchema, "sa=10", "initiator-spi"), `"efe075f9518bf412"`},
		{statePath(ipsecSchema, "sa=10", "encr-keysize"), `256`},
		{statePath(ipsecSchema, "sa=10", "established-at"), strconv.Itoa(systemStart - 300)},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "name"), `"SITE-B-tunnel-1"`},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "encap"), `true`},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "spi-in"), `"c48ff0bd"`},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "local-ts"), `["192.0.2.0/25"]`},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "installed-at"), strconv.Itoa(systemStart - 200)},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "counters", "bytes-in"), `18446744073709551615`},
		{statePath(ipsecSchema, "sa=10", "child-sa=3", "counters", "packets-out"), `3`},
		// An SA that is connecting has neither a time nor children.
		{statePath(ipsecSchema, "sa=8", "state"), `"CONNECTING"`},
		{statePath(ipsecSchema, "sa=8", "established-at"), ``},
		{statePath(ipsecSchema, "sa=8", "child-sa"), ``},
	})
	// What ticks is not in the model.
	for _, ticking := range []string{"rekey", "reauth", "life-time", "use-in", "tasks"} {
		if strings.Contains(plain(tree), ticking) {
			t.Errorf("the tree holds %s: %s", ticking, plain(tree))
		}
	}
}

func TestIPsecRemoteAccess(t *testing.T) {
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(ipsecConnections, ipsecSAs), nil)
	checkValues(t, tree, []leafWant{
		{statePath(ipsecSchema, "connection=ra-USERS", "remote-address"), `["%any"]`},
		{statePath(ipsecSchema, "connection=ra-USERS", "child=USERS-client", "remote-ts"), `["dynamic"]`},
		{statePath(ipsecSchema, "sa=9", "name"), `"ra_users"`},
		{statePath(ipsecSchema, "sa=9", "remote-eap-id"), `"alice"`},
		{statePath(ipsecSchema, "sa=9", "remote-vip"), `["192.0.2.130"]`},
		{statePath(ipsecSchema, "sa=9", "nat-any"), `true`},
		{statePath(ipsecSchema, "sa=9", "initiator"), ``},
		{statePath(ipsecSchema, "sa=9", "child-sa=4", "remote-ts"), `["192.0.2.130/32"]`},
	})
	// Two sessions of one profile are two SAs of one name.
	second := strings.Replace(strings.Replace(statetest.IPsecSARemote, `"uniqueid":"9"`, `"uniqueid":"11"`, 1), `"alice"`, `"bob"`, 1)
	tree = readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(ipsecConnections, `[`+statetest.IPsecSARemote+`,`+second+`]`), nil)
	checkValues(t, tree, []leafWant{
		{statePath(ipsecSchema, "sa=9", "remote-eap-id"), `"alice"`},
		{statePath(ipsecSchema, "sa=11", "remote-eap-id"), `"bob"`},
		{statePath(ipsecSchema, "sa=11", "name"), `"ra_users"`},
	})
}

func TestIPsecUnconfigured(t *testing.T) {
	refused := &vyosapi.QueryError{Query: queryConnectionsIpsec, Name: "UnconfiguredSubsystem", Unconfigured: true, Message: "IPsec not initialized"}
	q := ipsecStub(`[]`, `[]`).fail(queryConnectionsIpsec, "", refused).fail(querySaIpsec, "", refused)
	_, _, err := ipsec(Options{}).Read(context.Background(), q, nil)
	var qe *vyosapi.QueryError
	if !errors.As(err, &qe) || !qe.Unconfigured {
		t.Fatalf("err = %v", err)
	}
	// The poller serves the area without data.
	log := &logRecorder{}
	p := NewPoller(ipsec(Options{}), q, time.Hour, slog.New(log), NewRouterFaults(slog.New(log)), time.Now)
	p.poll(context.Background())
	snap, _ := p.Current()
	if snap == nil || plain(snap.Tree) != `{"ipsec-oper":{}}` {
		t.Fatalf("snapshot %+v, want the empty tree", snap)
	}
	if log.count("ipsec is not configured on the router") != 1 || log.count("cannot read") != 0 {
		t.Errorf("log:\n%s", log.all())
	}
	// The daemon stops between the two queries.
	q = ipsecStub(ipsecConnections, `[]`).fail(querySaIpsec, "", refused)
	if _, _, err := ipsec(Options{}).Read(context.Background(), q, nil); !errors.As(err, &qe) || !qe.Unconfigured {
		t.Errorf("SAs refused: err = %v", err)
	}
}

func TestIPsecFails(t *testing.T) {
	down := errors.New("router down")
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"connections fail", ipsecStub(ipsecConnections, ipsecSAs).fail(queryConnectionsIpsec, "", down)},
		{"SAs fail", ipsecStub(ipsecConnections, ipsecSAs).fail(querySaIpsec, "", down)},
		{"connections are no list", ipsecStub(`{}`, ipsecSAs)},
		{"SAs are no list", ipsecStub(ipsecConnections, `"x"`)},
	} {
		_, _, err := ipsec(Options{}).Read(context.Background(), c.q, nil)
		var qe *vyosapi.QueryError
		if err == nil || errors.As(err, &qe) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestIPsecNoSAs(t *testing.T) {
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(ipsecConnections, `[]`), nil)
	checkValues(t, tree, []leafWant{
		{statePath(ipsecSchema, "sa"), ``},
		{statePath(ipsecSchema, "connection=DEAD", "state"), `"down"`},
	})
	// SAs without connections, and neither.
	tree = readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(`[]`, ipsecSAs), nil)
	checkValues(t, tree, []leafWant{{statePath(ipsecSchema, "connection"), ``}, {statePath(ipsecSchema, "sa=10", "state"), `"ESTABLISHED"`}})
	tree = readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(`[]`, `[]`), nil)
	if got := plain(tree); got != `{"ipsec-oper":{}}` {
		t.Errorf("nothing listed: %s", got)
	}
}

func TestIPsecOdd(t *testing.T) {
	connections := `[7,
		{"ike_connection_state":"up"},
		{"ike_connection_name":"A","ike_connection_state":"up","ike_remote_address":"198.51.100.2","ike_proposal":{"key_size":"big"},"children":[{"state":"up"},{"name":"A-1","state":"","esp_proposal":7},{"name":"A-1","state":"up"},"x"]},
		{"ike_connection_name":"A","ike_connection_state":"down"},
		{"ike_connection_name":"B","ike_proposal":[1],"children":{"x":1}}]`
	sas := `["x",
		{"a":{"uniqueid":"1"},"b":{"uniqueid":"2"}},
		{},
		{"a":7},
		{"a":{"state":"ESTABLISHED"}},
		{"a":{"uniqueid":"5","initiator":"no","nat_local":"maybe","nat_any":true,"local_port":"4500 udp","version":"two","established":"3 minutes","remote_vips":"192.0.2.130",
			"child_sas":{"a_1_1":{"name":"A-1","state":"INSTALLED"},"a_1_2":{"uniqueid":"2","encap":"no","bytes_in":"-1","packets_in":"12 pkts","install_time":"soon","reqid":"1"},"a_1_3":{"uniqueid":"2"},"a_1_4":7,"a_2_5":{"state":"x"}}}},
		{"a":{"uniqueid":"5","state":"CONNECTING"}},
		{"c":{"uniqueid":"x7","child_sas":[1]}}]`
	want := []string{
		"ShowConnectionsIpsec entry 0",
		"connection without name",
		"connection A proposal key-size",
		"connection A child without name",
		"connection A child A-1 proposal",
		"connection A child A-1 (again)",
		"connection A child entry 3",
		"connection A (again)",
		"connection B proposal",
		"connection B child",
		"ShowSaIpsec entry 0",
		"ShowSaIpsec entry 1",
		"ShowSaIpsec entry 2",
		"ShowSaIpsec entry 3",
		"sa a without uniqueid",
		"sa 5 version",
		"sa 5 local-port",
		"sa 5 nat-local",
		"sa 5 established-at",
		"sa 5 child-sa A-1 without uniqueid",
		"sa 5 child-sa 2 packets-in",
		"sa 5 child-sa 2 bytes-in",
		"sa 5 child-sa 2 installed-at",
		"sa 5 child-sa 2 (again)",
		"sa 5 child-sa a_1_4",
		"sa 5 child-sa a_2_5 without uniqueid",
		"sa 5 (again)",
		"sa x7 child-sa",
	}
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(connections, sas), nil, want...)
	const doc = `{"ipsec-oper":{"connection":[` +
		`{"name":"A","state":"up","remote-address":["198.51.100.2"],"child":[{"name":"A-1"}]},` +
		`{"name":"B"}],` +
		`"sa":[{"unique-id":"5","name":"a","initiator":false,"remote-vip":["192.0.2.130"],"nat-any":true,"child-sa":[{"unique-id":"2","reqid":1,"encap":false}]},` +
		`{"unique-id":"x7","name":"c"}]}}`
	if got := plain(tree); got != doc {
		t.Errorf("got  %s\nwant %s", got, doc)
	}
}

func TestIPsecStable(t *testing.T) {
	aged := func(established, installed string) *stubQuerier {
		sa := strings.Replace(statetest.IPsecSAUp, `"established":"300"`, `"established":"`+established+`"`, 1)
		sa = strings.Replace(sa, `"install_time":"200"`, `"install_time":"`+installed+`"`, 1)
		return ipsecStub(ipsecConnections, `[`+sa+`]`)
	}
	at := func(tree *data.Node) [2]string {
		return [2]string{value(t, tree, statePath(ipsecSchema, "sa=10", "established-at")...), value(t, tree, statePath(ipsecSchema, "sa=10", "child-sa=3", "installed-at")...)}
	}
	first := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), aged("300", "200"), nil)
	began := at(first)
	if want := [2]string{strconv.Itoa(systemStart - 300), strconv.Itoa(systemStart - 200)}; began != want {
		t.Fatalf("times %v, want %v", began, want)
	}
	// A second later the router's ages may not have moved, or by two.
	for _, ages := range [][2]string{{"300", "200"}, {"301", "201"}, {"302", "202"}} {
		next := readArea(t, ipsec(Options{clock: fixedClock(systemStart + 1)}), aged(ages[0], ages[1]), first)
		if got := at(next); got != began {
			t.Errorf("ages %v a second later: times %v, were %v", ages, got, began)
		}
	}
	// The same ids with an SA that is 100 s younger and a child rekeyed now.
	next := readArea(t, ipsec(Options{clock: fixedClock(systemStart + 1)}), aged("201", "0"), first)
	if got, want := at(next), [2]string{strconv.Itoa(systemStart - 200), strconv.Itoa(systemStart + 1)}; got != want {
		t.Errorf("a younger SA: times %v, want %v", got, want)
	}
	// The area was not configured at the poll before.
	next = readArea(t, ipsec(Options{clock: fixedClock(systemStart + 1)}), aged("300", "200"), data.Empty(ipsecSchema.Root))
	if got, want := at(next), [2]string{strconv.Itoa(systemStart - 299), strconv.Itoa(systemStart - 199)}; got != want {
		t.Errorf("after an empty tree: times %v, want %v", got, want)
	}
}

func TestIPsecOrder(t *testing.T) {
	sa := func(id, child1, child2 string) string {
		return `{"x":{"uniqueid":"` + id + `","child_sas":{"b":{"uniqueid":"` + child1 + `"},"a":{"uniqueid":"` + child2 + `"}}}}`
	}
	connections := `[{"ike_connection_name":"b","children":[{"name":"b-2"},{"name":"b-10"},{"name":"B-1"}]},{"ike_connection_name":"a"},{"ike_connection_name":"C"}]`
	tree := readArea(t, ipsec(Options{clock: fixedClock(systemStart)}), ipsecStub(connections, `[`+sa("10", "20", "3")+`,`+sa("9", "100", "99")+`,`+sa("100", "1", "2")+`]`), nil)
	const want = `{"ipsec-oper":{"connection":[{"name":"C"},{"name":"a"},{"name":"b","child":[{"name":"B-1"},{"name":"b-10"},{"name":"b-2"}]}],` +
		`"sa":[{"unique-id":"9","name":"x","child-sa":[{"unique-id":"99"},{"unique-id":"100"}]},` +
		`{"unique-id":"10","name":"x","child-sa":[{"unique-id":"3"},{"unique-id":"20"}]},` +
		`{"unique-id":"100","name":"x","child-sa":[{"unique-id":"1"},{"unique-id":"2"}]}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// No leaf of the model can hold key material.
func TestIPsecNoSecrets(t *testing.T) {
	allowed := map[string]bool{"encr-keysize": true, "key-size": true}
	var check func(n *schema.Node)
	check = func(n *schema.Node) {
		for _, word := range []string{"key", "secret", "psk", "cert", "password"} {
			if strings.Contains(n.Name, word) && !allowed[n.Name] {
				t.Errorf("the model has a node %s", n.Name)
			}
		}
		for _, c := range n.Children {
			check(c)
		}
	}
	check(ipsecSchema.Root)
}
