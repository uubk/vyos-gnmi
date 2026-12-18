package data

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"
)

func pathText(p kit.Path) string {
	s := ""
	for _, e := range p.Elems() {
		s += "/" + e.Name
		for k, v := range e.Keys {
			s += "[" + k + "=" + v + "]"
		}
	}
	return s
}

func TestLeaves(t *testing.T) {
	cases := []struct {
		name, old, new, under string
		want                  []string
	}{
		{"equal", editBase, editBase, "/vyos", nil},
		{"leaf changed", `{"system":{"host-name":"a"}}`, `{"system":{"host-name":"b"}}`, "/vyos",
			[]string{`/vyos/system/host-name "b"`}},
		{"number", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"}}}}`, `{"interfaces":{"ethernet":{"eth0":{"mtu":"9000"}}}}`, "/vyos/interfaces",
			[]string{`/vyos/interfaces/ethernet[name=eth0]/mtu 9000`}},
		{"leaf removed", `{"system":{"host-name":"a"}}`, `{"system":{}}`, "/vyos",
			[]string{`delete /vyos/system/host-name`}},
		{"entry removed", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"},"eth1":{}}}}`, `{"interfaces":{"ethernet":{"eth1":{}}}}`, "/vyos",
			[]string{`delete /vyos/interfaces/ethernet[name=eth0]`}},
		{"container removed", `{"service":{"ssh":{"port":"22"}},"system":{}}`, `{"system":{}}`, "/vyos",
			[]string{`delete /vyos/service`}},
		{"entry added", `{}`, `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500","disable":{},"address":["a","b"]}}}}`, "/vyos",
			[]string{`/vyos/interfaces/ethernet[name=eth0]/address ["a","b"]`, `/vyos/interfaces/ethernet[name=eth0]/disable [null]`,
				`/vyos/interfaces/ethernet[name=eth0]/mtu 1500`, `/vyos/interfaces/ethernet[name=eth0]/name "eth0"`}},
		{"empty entry added", `{"interfaces":{}}`, `{"interfaces":{"ethernet":{"eth1":{}}}}`, "/vyos",
			[]string{`/vyos/interfaces/ethernet[name=eth1]/name "eth1"`}},
		{"empty container added", `{}`, `{"service":{"ssh":{}}}`, "/vyos",
			[]string{`/vyos/service/ssh {}`}},
		{"leaf-list changed", `{"interfaces":{"ethernet":{"eth0":{"address":["a","b"]}}}}`, `{"interfaces":{"ethernet":{"eth0":{"address":["b"]}}}}`, "/vyos",
			[]string{`/vyos/interfaces/ethernet[name=eth0]/address ["b"]`}},
		{"flag removed", `{"interfaces":{"ethernet":{"eth0":{"disable":{}}}}}`, `{"interfaces":{"ethernet":{"eth0":{}}}}`, "/vyos",
			[]string{`delete /vyos/interfaces/ethernet[name=eth0]/disable`}},
		{"entries reordered", `{"interfaces":{"ethernet":{"eth0":{},"eth1":{}}}}`, `{"interfaces":{"ethernet":{"eth1":{},"eth0":{}}}}`, "/vyos", nil},
		{"change outside the path", `{"system":{"host-name":"a"}}`, `{"system":{"host-name":"b"}}`, "/vyos/interfaces", nil},
		{"under a leaf", `{"system":{"host-name":"a"}}`, `{"system":{"host-name":"b"}}`, "/vyos/system/host-name",
			[]string{`/vyos/system/host-name "b"`}},
		{"under an entry", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"},"eth1":{"mtu":"1500"}}}}`, `{"interfaces":{"ethernet":{"eth0":{"mtu":"9000"},"eth1":{"mtu":"9000"}}}}`,
			"/vyos/interfaces/ethernet[name=eth1]", []string{`/vyos/interfaces/ethernet[name=eth1]/mtu 9000`}},
		{"under a whole list", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"},"eth1":{}}}}`, `{"interfaces":{"ethernet":{"eth0":{"mtu":"9000"},"eth2":{}}}}`,
			"/vyos/interfaces/ethernet", []string{`/vyos/interfaces/ethernet[name=eth0]/mtu 9000`, `/vyos/interfaces/ethernet[name=eth2]/name "eth2"`, `delete /vyos/interfaces/ethernet[name=eth1]`}},
		{"parent of the path removed", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"}}}}`, `{}`, "/vyos/interfaces/ethernet[name=eth0]/mtu",
			[]string{`delete /vyos/interfaces/ethernet[name=eth0]/mtu`}},
		{"path appears", `{}`, `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"}}}}`, "/vyos/interfaces/ethernet[name=eth0]",
			[]string{`/vyos/interfaces/ethernet[name=eth0]/mtu 1500`, `/vyos/interfaces/ethernet[name=eth0]/name "eth0"`}},
		{"absent before and after", `{}`, `{"system":{}}`, "/vyos/interfaces", nil},
	}
	for _, c := range cases {
		updates, deletes := kit.Leaves(mustTree(t, c.old), mustTree(t, c.new), mustPath(t, c.under))
		var got []string
		for _, u := range updates {
			got = append(got, pathText(u.Path)+" "+string(kit.JSON(u.Node, false)))
			if u.Node.Schema() != u.Path.Schema() {
				t.Errorf("%s: %s has another schema node than its path", c.name, pathText(u.Path))
			}
		}
		sort.Strings(got)
		for _, d := range deletes {
			got = append(got, "delete "+pathText(d))
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// items is a state tree with the items first to last-1; mtu gives each its
// MTU.
func items(t testing.TB, first, last int, mtu func(i int) int) *kit.Node {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"test-oper":{"item":[`)
	for i := first; i < last; i++ {
		if i > first {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"name":"k%d","mtu":%d}`, i, mtu(i))
	}
	b.WriteString(`]}}`)
	tree, err := kit.Build(stateRoot, []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestLeavesLargeList(t *testing.T) {
	old := items(t, 0, 5000, func(int) int { return 1500 })
	tree := items(t, 2500, 7500, func(i int) int {
		if i < 5000 && i%2 == 0 {
			return 9000
		}
		return 1500
	})
	updates, deletes := kit.Leaves(old, tree, statePath(t, kit.Elem{Name: "test-oper"}))
	var got, want []string
	for _, d := range deletes {
		got = append(got, "delete "+pathText(d))
	}
	for _, u := range updates {
		got = append(got, pathText(u.Path)+" "+string(kit.JSON(u.Node, false)))
	}
	for i := range 2500 {
		want = append(want, fmt.Sprintf("delete /test-oper/item[name=k%d]", i))
	}
	for i := 2500; i < 7500; i++ {
		entry := fmt.Sprintf("/test-oper/item[name=k%d]", i)
		switch {
		case i >= 5000:
			want = append(want, entry+fmt.Sprintf(`/name "k%d"`, i), entry+"/mtu 1500")
		case i%2 == 0:
			want = append(want, entry+"/mtu 9000")
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d changes, want %d", len(got), len(want))
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Fatalf("change %d: %s, want %s", i, got[i], want[i])
			}
		}
	}
}
