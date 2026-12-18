package state

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

const neighborQuery = "ShowNeighbor"

// neighborStub answers every neighbour query with no entries; answers
// replaces some, keyed like "inet reachable".
func neighborStub(answers map[string]string) *stubQuerier {
	q := &stubQuerier{}
	for _, family := range []string{"inet", "inet6"} {
		for _, state := range []string{"reachable", "stale", "failed", "permanent"} {
			answer, ok := answers[family+" "+state]
			if !ok {
				answer = `[]`
			}
			q.set(neighborQuery, "family: "+family+", state: "+state, answer)
		}
	}
	return q
}

func TestNeighbors(t *testing.T) {
	tree := readArea(t, neighbors(), neighborStub(map[string]string{
		"inet reachable":  recorded(t, "neighbor-inet-reachable.json", neighborQuery),
		"inet stale":      recorded(t, "neighbor-inet-stale.json", neighborQuery),
		"inet failed":     recorded(t, "neighbor-inet-failed.json", neighborQuery),
		"inet6 reachable": recorded(t, "neighbor-inet6-reachable.json", neighborQuery),
	}), nil)
	golden(t, tree, "neighbors.gnmi.json")
	if got := value(t, tree, statePath(neighborsSchema, "interface=eth1", "neighbor=10.99.0.2", "lladdr")...); got != `"52:54:00:02:00:01"` {
		t.Errorf("lladdr of 10.99.0.2 = %s", got)
	}
	if got := value(t, tree, statePath(neighborsSchema, "interface=eth1", "neighbor=fe80::5054:ff:fe02:1", "router")...); got != `true` {
		t.Errorf("router of the IPv6 neighbour = %s", got)
	}
}

func TestNeighborsMerge(t *testing.T) {
	tree := readArea(t, neighbors(), neighborStub(map[string]string{
		"inet reachable": `[{"dst":"192.0.2.10","dev":"eth1","lladdr":"00:00:5e:00:53:0a","state":["REACHABLE"]},{"dst":"192.0.2.9","dev":"eth1","lladdr":"00:00:5e:00:53:09","state":["REACHABLE"]}]`,
		"inet stale":     `[{"dst":"192.0.2.10","dev":"eth1","lladdr":"00:00:5e:00:53:0a","state":["STALE"]},{"dst":"192.0.2.1","dev":"eth0","lladdr":"00:00:5e:00:53:01","state":["STALE"]}]`,
		"inet failed":    `[{"dst":"192.0.2.77","dev":"eth1","state":["FAILED"]},{"dev":"eth1"},{"dst":"192.0.2.78","dev":"eth1","state":"FAILED","lladdr":7}]`,
		"inet6 stale":    `[{"dst":"2001:db8::2","dev":"eth1","lladdr":"00:00:5e:00:53:02","router":null,"state":["STALE"]},{"dst":"2001:db8::3","dev":"eth1","lladdr":"00:00:5e:00:53:03","state":["STALE"]},{"dst":"2001:db8::4","dev":"eth1","router":false,"state":["STALE"]}]`,
	}), nil, "neighbor without dev or dst (family: inet, state: failed)")
	want := `{"neighbors-oper":{"interface":[` +
		`{"name":"eth0","neighbor":[{"address":"192.0.2.1","family":"inet","lladdr":"00:00:5e:00:53:01","state":["STALE"]}]},` +
		`{"name":"eth1","neighbor":[` +
		`{"address":"192.0.2.9","family":"inet","lladdr":"00:00:5e:00:53:09","state":["REACHABLE"]},` +
		`{"address":"192.0.2.10","family":"inet","lladdr":"00:00:5e:00:53:0a","state":["REACHABLE","STALE"]},` +
		`{"address":"192.0.2.77","family":"inet","state":["FAILED"]},` +
		`{"address":"192.0.2.78","family":"inet","lladdr":"7","state":["FAILED"]},` +
		`{"address":"2001:db8::2","family":"inet6","lladdr":"00:00:5e:00:53:02","router":true,"state":["STALE"]},` +
		`{"address":"2001:db8::3","family":"inet6","lladdr":"00:00:5e:00:53:03","state":["STALE"]},` +
		`{"address":"2001:db8::4","family":"inet6","router":false,"state":["STALE"]}]}]}}`
	if got := plain(tree); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestNeighborsGrace(t *testing.T) {
	a := `{"dst":"192.0.2.1","dev":"eth0","lladdr":"00:00:5e:00:53:01","state":["REACHABLE"]}`
	b := `{"dst":"2001:db8::2","dev":"eth1","lladdr":"00:00:5e:00:53:02","router":null,"state":["STALE"]}`
	servedA := `{"name":"eth0","neighbor":[{"address":"192.0.2.1","family":"inet","lladdr":"00:00:5e:00:53:01","state":["REACHABLE"]}]}`
	servedB := func(state string) string {
		return `{"name":"eth1","neighbor":[{"address":"2001:db8::2","family":"inet6","lladdr":"00:00:5e:00:53:02","router":true,"state":["` + state + `"]}]}`
	}
	both := map[string]string{"inet reachable": `[` + a + `]`, "inet6 stale": `[` + b + `]`}
	onlyA := map[string]string{"inet reachable": `[` + a + `]`}
	tree := func(interfaces ...string) string {
		return `{"neighbors-oper":{"interface":[` + strings.Join(interfaces, ",") + `]}}`
	}

	first := readArea(t, neighbors(), neighborStub(both), nil)
	if got, want := plain(first), tree(servedA, servedB("STALE")); got != want {
		t.Fatalf("poll 1:\n got %s\nwant %s", got, want)
	}
	// Missing once: kept, and marked.
	second := readArea(t, neighbors(), neighborStub(onlyA), first)
	if got, want := plain(second), tree(servedA, servedB("MISSING")); got != want {
		t.Fatalf("poll 2:\n got %s\nwant %s", got, want)
	}
	// Missing twice: gone.
	if got, want := plain(readArea(t, neighbors(), neighborStub(onlyA), second)), tree(servedA); got != want {
		t.Errorf("poll 3 without B:\n got %s\nwant %s", got, want)
	}
	// Back: with its real state.
	if got, want := plain(readArea(t, neighbors(), neighborStub(both), second)), tree(servedA, servedB("STALE")); got != want {
		t.Errorf("poll 3 with B:\n got %s\nwant %s", got, want)
	}
	// The router's table empty: every entry is kept once.
	if got, want := plain(readArea(t, neighbors(), neighborStub(nil), first)), `{"neighbors-oper":{"interface":[`+
		`{"name":"eth0","neighbor":[{"address":"192.0.2.1","family":"inet","lladdr":"00:00:5e:00:53:01","state":["MISSING"]}]},`+servedB("MISSING")+`]}}`; got != want {
		t.Errorf("all missing:\n got %s\nwant %s", got, want)
	}
}

func TestNeighborsLarge(t *testing.T) {
	var entries []string
	for i := range 1000 {
		entries = append(entries, fmt.Sprintf(`{"dst":"10.1.%d.%d","dev":"eth1","lladdr":"00:00:5e:00:%02x:%02x","state":["STALE"]}`, i/250, i%250+1, i/250, i%250))
	}
	q := neighborStub(map[string]string{"inet stale": `[` + strings.Join(entries, ",") + `]`})
	start := time.Now()
	tree := readArea(t, neighbors(), q, nil)
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
	p, err := data.Resolve(tree.Schema(), statePath(neighborsSchema, "interface=eth1", "neighbor"))
	if err != nil {
		t.Fatal(err)
	}
	list, ok := data.Lookup(tree, p)
	if !ok || len(list.Children()) != 1000 {
		t.Fatalf("entries: %v", ok)
	}
	if first, last := list.Children()[0].Keys()[list.Schema().Keys[0]], list.Children()[999].Keys()[list.Schema().Keys[0]]; first != "10.1.0.1" || last != "10.1.3.250" {
		t.Errorf("first %s, last %s", first, last)
	}
}

func TestNeighborsQueries(t *testing.T) {
	q := neighborStub(nil)
	readArea(t, neighbors(), q, nil)
	want := []string{
		"ShowNeighbor(family: inet, state: reachable)", "ShowNeighbor(family: inet, state: stale)",
		"ShowNeighbor(family: inet, state: failed)", "ShowNeighbor(family: inet, state: permanent)",
		"ShowNeighbor(family: inet6, state: reachable)", "ShowNeighbor(family: inet6, state: stale)",
		"ShowNeighbor(family: inet6, state: failed)", "ShowNeighbor(family: inet6, state: permanent)",
	}
	if !reflect.DeepEqual(q.calls, want) {
		t.Errorf("queries %q", q.calls)
	}

	down := errors.New("router down")
	q = neighborStub(nil).fail(neighborQuery, "family: inet6, state: reachable", down)
	_, _, err := neighbors().Read(context.Background(), q, nil)
	if !errors.Is(err, down) || !strings.Contains(err.Error(), "family: inet6, state: reachable") || len(q.calls) != 5 {
		t.Errorf("err = %v after %d queries", err, len(q.calls))
	}
	_, _, err = neighbors().Read(context.Background(), neighborStub(map[string]string{"inet stale": `{}`}), nil)
	if err == nil || !strings.Contains(err.Error(), "family: inet, state: stale") {
		t.Errorf("an answer that is no list: %v", err)
	}
}
