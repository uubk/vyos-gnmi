package data

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"
)

func commandLines(cmds []Command) []string {
	var lines []string
	for _, c := range cmds {
		op := "set"
		if c.Delete {
			op = "delete"
		}
		lines = append(lines, op+" "+strings.Join(c.Path, "|"))
	}
	return lines
}

func TestCommands(t *testing.T) {
	odd := "a b \"c\" #d\nü"
	cases := []struct {
		name, old, new string
		want           []string
	}{
		{"nothing", editBase, editBase, nil},
		{"leaf changed", `{"system":{"host-name":"a"}}`, `{"system":{"host-name":"b"}}`, []string{"set system|host-name|b"}},
		{"leaf added", `{"system":{}}`, `{"system":{"host-name":"b"}}`, []string{"set system|host-name|b"}},
		{"leaf removed", `{"system":{"host-name":"a"}}`, `{"system":{}}`, []string{"delete system|host-name"}},
		{"container removed", `{"system":{"host-name":"a"}}`, `{}`, []string{"delete system"}},
		{"empty container added", `{}`, `{"service":{"ssh":{}}}`, []string{"set service|ssh"}},
		{"entry removed", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"},"eth1":{}}}}`, `{"interfaces":{"ethernet":{"eth1":{}}}}`,
			[]string{"delete interfaces|ethernet|eth0"}},
		{"last entry removed", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"}}}}`, `{"interfaces":{}}`,
			[]string{"delete interfaces|ethernet"}},
		{"empty entry added", `{}`, `{"interfaces":{"dummy":{"dum0":{}}}}`, []string{"set interfaces|dummy|dum0"}},
		{"entry with leaves added", `{}`, `{"interfaces":{"dummy":{"dum0":{"description":"x","disable":{}}}}}`,
			[]string{"set interfaces|dummy|dum0|description|x", "set interfaces|dummy|dum0|disable"}},
		{"flag added", `{"interfaces":{"ethernet":{"eth0":{}}}}`, `{"interfaces":{"ethernet":{"eth0":{"disable":{}}}}}`,
			[]string{"set interfaces|ethernet|eth0|disable"}},
		{"flag removed", `{"interfaces":{"ethernet":{"eth0":{"disable":{}}}}}`, `{"interfaces":{"ethernet":{"eth0":{}}}}`,
			[]string{"delete interfaces|ethernet|eth0|disable"}},
		{"leaf-list reordered", `{"interfaces":{"ethernet":{"eth0":{"address":["a","b"]}}}}`, `{"interfaces":{"ethernet":{"eth0":{"address":["b","a"]}}}}`,
			[]string{"delete interfaces|ethernet|eth0|address", "set interfaces|ethernet|eth0|address|b", "set interfaces|ethernet|eth0|address|a"}},
		// The router may hold values of the list that the schema's type hides.
		{"leaf-list added where its parent was", `{"interfaces":{"ethernet":{"eth0":{}}}}`, `{"interfaces":{"ethernet":{"eth0":{"address":["a","b"]}}}}`,
			[]string{"delete interfaces|ethernet|eth0|address", "set interfaces|ethernet|eth0|address|a", "set interfaces|ethernet|eth0|address|b"}},
		{"leaf-list in a new entry", `{}`, `{"interfaces":{"ethernet":{"eth0":{"address":["a"]}}}}`,
			[]string{"set interfaces|ethernet|eth0|address|a"}},
		{"odd value", `{"interfaces":{"ethernet":{"eth0":{}}}}`, `{"interfaces":{"ethernet":{"eth0":{"description":"a b \"c\" #d\nü"}}}}`,
			[]string{"set interfaces|ethernet|eth0|description|" + odd}},
		{"renamed node", `{"interfaces":{"tunnel":{"tun0":{}}}}`, `{"interfaces":{"tunnel":{"tun0":{"6rd-prefix":"2001:db8::/32"}}}}`,
			[]string{"set interfaces|tunnel|tun0|6rd-prefix|2001:db8::/32"}},
		{"deletes before sets", `{"system":{"host-name":"a"},"service":{"ssh":{}}}`, `{"system":{"host-name":"b"}}`,
			[]string{"delete service", "set system|host-name|b"}},
		{"entries reordered only", `{"interfaces":{"ethernet":{"eth0":{},"eth1":{}}}}`, `{"interfaces":{"ethernet":{"eth1":{},"eth0":{}}}}`, nil},
	}
	for _, c := range cases {
		got := commandLines(Commands(mustTree(t, c.old), mustTree(t, c.new)))
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestCommandsUnknownSurvives(t *testing.T) {
	old, unknown, err := FromVyOS(pinned, []byte(`{"interfaces":{"ethernet":{"eth0":{"frobnicate":"x","description":"a","mtu":"1500"}}}}`))
	if err != nil || len(unknown) != 1 {
		t.Fatalf("unknown %v, err %v", unknown, err)
	}
	p := mustPath(t, "/vyos/interfaces/ethernet[name=eth0]")
	v, err := kit.ParseJSON(p, []byte(`{"description":"b"}`))
	if err != nil {
		t.Fatal(err)
	}
	replaced, err := kit.Replace(old, p, v)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"delete interfaces|ethernet|eth0|mtu", "set interfaces|ethernet|eth0|description|b"}
	if got := commandLines(Commands(old, replaced)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A replace that drops a container the schema knows deletes it whole, also
// what the schema does not know below it: that is what a replace asks for.
func TestCommandsReplaceDropsContainer(t *testing.T) {
	old, unknown, err := FromVyOS(pinned, []byte(`{"service":{"ssh":{"newknob":"x","port":"22"},"ntp":{}}}`))
	if err != nil || len(unknown) != 1 {
		t.Fatalf("unknown %v, err %v", unknown, err)
	}
	p := mustPath(t, "/vyos/service")
	v, err := kit.ParseJSON(p, []byte(`{"ntp":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	replaced, err := kit.Replace(old, p, v)
	if err != nil {
		t.Fatal(err)
	}
	if got := commandLines(Commands(old, replaced)); !reflect.DeepEqual(got, []string{"delete service|ssh"}) {
		t.Errorf("got %q", got)
	}
}

// dummies is a configuration with the dummy interfaces first to last-1;
// description gives each its description.
func dummies(t testing.TB, first, last int, description func(i int) string) *kit.Node {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"interfaces":{"dummy":{`)
	for i := first; i < last; i++ {
		if i > first {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"dum%d":{"description":%q}`, i, description(i))
	}
	b.WriteString(`}}}`)
	return mustTree(t, b.String())
}

func TestCommandsLargeList(t *testing.T) {
	old := dummies(t, 0, 2000, func(int) string { return "a" })
	tree := dummies(t, 1000, 3000, func(i int) string {
		if i < 2000 && i%2 == 0 {
			return "b"
		}
		return "a"
	})
	got := commandLines(Commands(old, tree))
	var want []string
	for i := range 1000 {
		want = append(want, fmt.Sprintf("delete interfaces|dummy|dum%d", i))
	}
	for i := 1000; i < 3000; i++ {
		switch {
		case i >= 2000:
			want = append(want, fmt.Sprintf("set interfaces|dummy|dum%d|description|a", i))
		case i%2 == 0:
			want = append(want, fmt.Sprintf("set interfaces|dummy|dum%d|description|b", i))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%d commands, want %d", len(got), len(want))
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Fatalf("command %d: %s, want %s", i, got[i], want[i])
			}
		}
	}
}
