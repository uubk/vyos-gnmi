package data

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"
)

const editBase = `{"interfaces":{"ethernet":{
	"eth0":{"address":["dhcp","10.0.0.1/24"],"description":"old","mtu":"1500","disable":{}},
	"eth1":{}}},
	"system":{"host-name":"r0"}}`

func TestEdit(t *testing.T) {
	eth0 := `{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"old","disable":[null],"mtu":1500}`
	rest := `,"system":{"host-name":"r0"}}}`
	base := `{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]}` + rest
	cases := []struct {
		name, op, path, value string
		want                  string // "" means kit.ErrBadValue
	}{
		{"update leaf", "update", "/vyos/system/host-name", `"r1"`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{"host-name":"r1"}}}`},
		{"update creates parents", "update", "/vyos/interfaces/dummy[name=dum0]/description", `"x"`,
			`{"vyos":{"interfaces":{"dummy":[{"name":"dum0","description":"x"}],"ethernet":[` + eth0 + `,{"name":"eth1"}]}` + rest},
		{"replace creates parents", "replace", "/vyos/service/ssh/port", `["22"]`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"service":{"ssh":{"port":[22]}}` + rest},
		{"replace entry drops omitted", "replace", "/vyos/interfaces/ethernet[name=eth0]", `{"description":"a"}`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","description":"a"},{"name":"eth1"}]}` + rest},
		{"update entry merges", "update", "/vyos/interfaces/ethernet[name=eth0]", `{"description":"a"}`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"a","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"replace whole list", "replace", "/vyos/interfaces/ethernet", `[{"name":"eth9"}]`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth9"}]}` + rest},
		{"replace whole list with nothing", "replace", "/vyos/interfaces/ethernet", `[]`,
			`{"vyos":{"interfaces":{}` + rest},
		{"update whole list merges by key", "update", "/vyos/interfaces/ethernet", `[{"name":"eth1","mtu":9000},{"name":"eth9"}]`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000},{"name":"eth9"}]}` + rest},
		{"update container merges", "update", "/vyos/interfaces", `{"ethernet":[{"name":"eth1","description":"b"}]}`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","description":"b"}]}` + rest},
		{"replace container", "replace", "/vyos/interfaces", `{"ethernet":[{"name":"eth1","description":"b"}]}`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth1","description":"b"}]}` + rest},
		{"body key equal to path key", "replace", "/vyos/interfaces/ethernet[name=eth1]", `{"name":"eth1","mtu":"9000"}`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"body key differs from path key", "replace", "/vyos/interfaces/ethernet[name=eth1]", `{"name":"eth2"}`, ""},
		{"write key leaf", "update", "/vyos/interfaces/ethernet[name=eth0]/name", `"eth5"`, ""},
		{"delete key leaf", "delete", "/vyos/interfaces/ethernet[name=eth0]/name", ``, ""},
		{"uint32 as number", "update", "/vyos/interfaces/ethernet[name=eth1]/mtu", `9000`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"uint32 as string", "update", "/vyos/interfaces/ethernet[name=eth1]/mtu", `"9000"`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","mtu":9000}]}` + rest},
		{"uint32 out of range", "update", "/vyos/interfaces/ethernet[name=eth1]/mtu", `70000`, ""},
		{"uint32 fraction", "update", "/vyos/interfaces/ethernet[name=eth1]/mtu", `1.5`, ""},
		{"uint32 bool", "update", "/vyos/interfaces/ethernet[name=eth1]/mtu", `true`, ""},
		{"string leaf given a number", "update", "/vyos/system/host-name", `5`, ""},
		{"flag set", "update", "/vyos/interfaces/ethernet[name=eth1]/disable", `[null]`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","disable":[null]}]}` + rest},
		{"flag given true", "update", "/vyos/interfaces/ethernet[name=eth1]/disable", `true`, ""},
		{"flag delete", "delete", "/vyos/interfaces/ethernet[name=eth0]/disable", ``,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"old","mtu":1500},{"name":"eth1"}]}` + rest},
		{"leaf-list keeps order and duplicates", "replace", "/vyos/interfaces/ethernet[name=eth0]/address", `["b","a","b"]`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","address":["b","a","b"],"description":"old","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"update leaf-list with nothing removes it", "update", "/vyos/interfaces/ethernet[name=eth0]/address", `[]`,
			`{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","description":"old","disable":[null],"mtu":1500},{"name":"eth1"}]}` + rest},
		{"update whole list with nothing changes nothing", "update", "/vyos/interfaces/ethernet", `[]`, base},
		{"replace with nothing below an absent entry creates nothing", "replace", "/vyos/interfaces/dummy[name=dum5]/address", `[]`, base},
		{"update with nothing below an absent entry creates nothing", "update", "/vyos/interfaces/dummy[name=dum5]/address", `[]`, base},
		{"leaf-list given a scalar", "replace", "/vyos/interfaces/ethernet[name=eth0]/address", `"a"`, ""},
		{"unknown member", "update", "/vyos/interfaces/ethernet[name=eth0]", `{"frobnicate":1}`, ""},
		{"object for a leaf", "update", "/vyos/system/host-name", `{"a":"b"}`, ""},
		{"empty value", "update", "/vyos/system/host-name", ``, ""},
		{"broken kit.JSON", "update", "/vyos/system/host-name", `{`, ""},
		{"array for a container", "update", "/vyos/system", `[]`, ""},
		{"entry without key in a list body", "update", "/vyos/interfaces/ethernet", `[{"mtu":1500}]`, ""},
		{"same entry twice", "update", "/vyos/interfaces/ethernet", `[{"name":"a"},{"name":"a"}]`, ""},
		{"same member twice", "update", "/vyos/system", `{"host-name":"a","vyos:host-name":"b"}`, ""},
		{"qualified members", "update", "/vyos/interfaces", `{"vyos:ethernet":[{"vyos:name":"eth1","vyos:description":"b"}]}`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1","description":"b"}]}` + rest},
		{"member of another module", "update", "/vyos/system", `{"other:host-name":"a"}`, ""},
		{"delete absent", "delete", "/vyos/interfaces/dummy[name=dum0]", ``, base},
		{"delete below absent", "delete", "/vyos/service/ssh/port", ``, base},
		{"delete entry", "delete", "/vyos/interfaces/ethernet[name=eth1]", ``,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `]}` + rest},
		{"delete last entries drops the list", "delete", "/vyos/interfaces/ethernet", ``,
			`{"vyos":{"interfaces":{}` + rest},
		{"delete leaf keeps its container", "delete", "/vyos/system/host-name", ``,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{}}}`},
		{"delete everything", "delete", "/vyos", ``, `{"vyos":{}}`},
		{"replace everything", "replace", "/vyos", `{"system":{"host-name":"n"}}`, `{"vyos":{"system":{"host-name":"n"}}}`},
		{"update everything", "update", "/vyos", `{"system":{"host-name":"n"}}`,
			`{"vyos":{"interfaces":{"ethernet":[` + eth0 + `,{"name":"eth1"}]},"system":{"host-name":"n"}}}`},
	}
	for _, c := range cases {
		tree := mustTree(t, editBase)
		p := mustPath(t, c.path)
		var got *kit.Node
		var err error
		if c.op == "delete" {
			got, err = kit.Delete(tree, p)
		} else {
			var v kit.Value
			if v, err = kit.ParseJSON(p, []byte(c.value)); err == nil {
				if c.op == "replace" {
					got, err = kit.Replace(tree, p, v)
				} else {
					got, err = kit.Update(tree, p, v)
				}
			}
		}
		if after := string(kit.RootJSON(tree, false)); after != base {
			t.Errorf("%s: the input tree changed:\n%s", c.name, after)
		}
		if c.want == "" {
			if !errors.Is(err, kit.ErrBadValue) {
				t.Errorf("%s: err = %v, want kit.ErrBadValue", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if s := string(kit.RootJSON(got, false)); s != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, s, c.want)
		}
	}
}

func TestParseOther(t *testing.T) {
	tree := mustTree(t, editBase)
	host := mustPath(t, "/vyos/system/host-name")
	addr := mustPath(t, "/vyos/interfaces/ethernet[name=eth1]/address")
	flag := mustPath(t, "/vyos/interfaces/ethernet[name=eth1]/disable")
	mtu := mustPath(t, "/vyos/interfaces/ethernet[name=eth1]/mtu")

	v, err := kit.ParseScalar(host, "r9")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := kit.Update(tree, host, v)
	if n, _ := kit.Lookup(got, host); n.Values()[0] != "r9" {
		t.Errorf("ParseScalar: %v", n.Values())
	}
	if v, err = kit.ParseScalar(mtu, "09000"); err != nil {
		t.Fatal(err)
	}
	got, _ = kit.Update(tree, mtu, v)
	if n, _ := kit.Lookup(got, mtu); n.Values()[0] != "9000" {
		t.Errorf("kit.ParseScalar canonical: %v", n.Values())
	}
	if v, err = kit.ParseList(addr, []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	got, _ = kit.Update(tree, addr, v)
	if n, _ := kit.Lookup(got, addr); len(n.Values()) != 2 || n.Values()[0] != "b" {
		t.Errorf("ParseList: %v", n.Values())
	}
	if v, err = kit.ParseFlag(flag); err != nil {
		t.Fatal(err)
	}
	got, _ = kit.Update(tree, flag, v)
	if _, ok := kit.Lookup(got, flag); !ok {
		t.Error("ParseFlag: flag is not set")
	}
	for name, err := range map[string]error{
		"scalar out of range": second(kit.ParseScalar(mtu, "5")),
		"scalar for a list":   second(kit.ParseScalar(addr, "a")),
		"scalar for a flag":   second(kit.ParseScalar(flag, "a")),
		"scalar for a key":    second(kit.ParseScalar(mustPath(t, "/vyos/interfaces/ethernet[name=eth1]/name"), "a")),
		"list for a leaf":     second(kit.ParseList(host, []string{"a"})),
		"flag for a leaf":     second(kit.ParseFlag(host)),
	} {
		if !errors.Is(err, kit.ErrBadValue) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func second(_ kit.Value, err error) error { return err }

func TestParseRoot(t *testing.T) {
	tree := mustTree(t, editBase)
	top := mustPath(t, "/vyos")
	for _, ok := range []string{`{"vyos":{"system":{"host-name":"n"}}}`, `{"vyos:vyos":{"system":{"host-name":"n"}}}`} {
		v, err := kit.ParseRoot(pinned, []byte(ok))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		got, err := kit.Replace(tree, top, v)
		if err != nil || string(kit.RootJSON(got, false)) != `{"vyos":{"system":{"host-name":"n"}}}` {
			t.Errorf("%s: %v %s", ok, err, kit.RootJSON(got, false))
		}
	}
	for _, bad := range []string{`{"x":{}}`, `{"vyos":{},"x":{}}`, `{}`, `[]`, `{"other:vyos":{}}`, `{"vyos":[]}`, ``} {
		if _, err := kit.ParseRoot(pinned, []byte(bad)); !errors.Is(err, kit.ErrBadValue) {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

func TestMergeListOrder(t *testing.T) {
	tree := mustTree(t, `{"interfaces":{"dummy":{
		"a":{"address":["10.0.0.1/32"],"description":"old"},
		"b":{"description":"old"},
		"c":{"address":["10.0.0.3/32"],"description":"old"},
		"d":{}}}}`)
	list := mustPath(t, "/vyos/interfaces/dummy")
	v, err := kit.ParseJSON(list, []byte(`[{"name":"e"},{"name":"c","description":"new"},{"name":"f","description":"new"},{"name":"a","description":"new"}]`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := kit.Update(tree, list, v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"vyos":{"interfaces":{"dummy":[` +
		`{"name":"a","address":["10.0.0.1/32"],"description":"new"},{"name":"b","description":"old"},` +
		`{"name":"c","address":["10.0.0.3/32"],"description":"new"},{"name":"d"},` +
		`{"name":"e"},{"name":"f","description":"new"}]}}}`
	if s := string(kit.RootJSON(got, false)); s != want {
		t.Errorf("merged:\n got %s\nwant %s", s, want)
	}
	for _, name := range []string{"b", "d"} {
		entry := mustPath(t, "/vyos/interfaces/dummy[name="+name+"]")
		before, _ := kit.Lookup(tree, entry)
		after, _ := kit.Lookup(got, entry)
		if before == nil || before != after {
			t.Errorf("the entry %s was built again", name)
		}
	}
	// A list that is absent is the new one.
	got, err = kit.Update(mustTree(t, `{"system":{"host-name":"r0"}}`), list, v)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"vyos":{"interfaces":{"dummy":[{"name":"e"},{"name":"c","description":"new"},{"name":"f","description":"new"},{"name":"a","description":"new"}]},"system":{"host-name":"r0"}}}`
	if s := string(kit.RootJSON(got, false)); s != want {
		t.Errorf("into nothing:\n got %s\nwant %s", s, want)
	}
}

// An update of 20000 entries, half of them new, into a list of 20000.
func BenchmarkMergeList(b *testing.B) {
	const n = 20000
	tree := dummies(b, 0, n, func(int) string { return "a" })
	list := mustPath(b, "/vyos/interfaces/dummy")
	var doc strings.Builder
	doc.WriteByte('[')
	for i := n / 2; i < n+n/2; i++ {
		if i > n/2 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `{"name":"dum%d","description":"b"}`, i)
	}
	doc.WriteByte(']')
	v, err := kit.ParseJSON(list, []byte(doc.String()))
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		got, err := kit.Update(tree, list, v)
		if err != nil {
			b.Fatal(err)
		}
		entries, _ := kit.Lookup(got, list)
		if len(entries.Children()) != n+n/2 {
			b.Fatalf("%d entries", len(entries.Children()))
		}
	}
}
