package data

import (
	"errors"
	"strings"
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"

	"github.com/uubk/vyos-gnmi/v2/internal/schematest"
)

var stateRoot = schematest.State().Root

const stateDoc = `{"test-oper":{"item":[{"name":"a","address":["x","y"],"counters":{"rx-bytes":18446744073709551615},"mtu":1500,"up":true,"size":18446744073709551615,"load":0.25}]}}`

func statePath(t *testing.T, elems ...kit.Elem) kit.Path {
	t.Helper()
	p, err := kit.Resolve(stateRoot, elems)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStateJSON(t *testing.T) {
	tree, err := kit.Build(stateRoot, []byte(stateDoc))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(kit.RootJSON(tree, false)); got != stateDoc {
		t.Errorf("plain:\n got %s\nwant %s", got, stateDoc)
	}
	want := `{"vyos-test-oper:test-oper":{"item":[{"name":"a","address":["x","y"],"counters":{"rx-bytes":"18446744073709551615"},"mtu":1500,"up":true,"size":"18446744073709551615","load":"0.25"}]}}`
	if got := string(kit.RootJSON(tree, true)); got != want {
		t.Errorf("ietf:\n got %s\nwant %s", got, want)
	}
	entry, ok := kit.Lookup(tree, statePath(t, kit.Elem{Name: "test-oper"}, kit.Elem{Name: "item", Keys: map[string]string{"name": "a"}}))
	if !ok {
		t.Fatal("no entry")
	}
	want = `{"vyos-test-oper:name":"a","vyos-test-oper:address":["x","y"],"vyos-test-oper:counters":{"rx-bytes":"18446744073709551615"},"vyos-test-oper:mtu":1500,"vyos-test-oper:up":true,"vyos-test-oper:size":"18446744073709551615","vyos-test-oper:load":"0.25"}`
	if got := string(kit.JSON(entry, true)); got != want {
		t.Errorf("entry:\n got %s\nwant %s", got, want)
	}
}

func TestStateResolve(t *testing.T) {
	item := map[string]string{"name": "a"}
	if _, err := kit.Resolve(stateRoot, []kit.Elem{{Name: "vyos-test-oper:test-oper"}, {Name: "vyos-test-oper:item", Keys: item}}); err != nil {
		t.Errorf("own module: %v", err)
	}
	for _, elems := range [][]kit.Elem{
		{{Name: "vyos:test-oper"}},
		{{Name: "test-oper"}, {Name: "vyos:item", Keys: item}},
	} {
		if _, err := kit.Resolve(stateRoot, elems); !errors.Is(err, kit.ErrNoNode) {
			t.Errorf("%v: err = %v, want kit.ErrNoNode", elems, err)
		}
	}
	if _, err := kit.Resolve(pinned, []kit.Elem{{Name: "vyos:vyos"}, {Name: "vyos:system"}}); err != nil {
		t.Errorf("configuration with vyos: %v", err)
	}
	if _, err := kit.Resolve(pinned, []kit.Elem{{Name: "vyos-test-oper:vyos"}}); !errors.Is(err, kit.ErrNoNode) {
		t.Errorf("configuration with another module: err = %v", err)
	}
}

func TestStateParse(t *testing.T) {
	entry := func(member string) string { return `{"test-oper":{"item":[{"name":"a",` + member + `}]}}` }
	counter := func(v string) string { return entry(`"counters":{"rx-bytes":` + v + `}`) }
	for _, c := range []struct{ doc, want string }{
		{counter(`7`), `"rx-bytes":7`},
		{counter(`"7"`), `"rx-bytes":7`},
		{counter(`9007199254740993`), `"rx-bytes":9007199254740993`},
		{entry(`"up":false`), `"up":false`},
		{entry(`"size":9007199254740993`), `"size":9007199254740993`},
		{entry(`"size":"7"`), `"size":7`},
		{entry(`"load":0.25`), `"load":0.25`},
		{entry(`"load":"0.25"`), `"load":0.25`},
		{entry(`"load":1`), `"load":1`},
		{entry(`"load":0.126`), `"load":0.13`},
		{entry(`"load":-1.5`), `"load":-1.5`},
	} {
		tree, err := kit.Build(stateRoot, []byte(c.doc))
		if err != nil {
			t.Errorf("%s: %v", c.doc, err)
			continue
		}
		if got := string(kit.RootJSON(tree, false)); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %s, want it to hold %s", c.doc, got, c.want)
		}
	}
	for _, doc := range []string{counter(`-1`), counter(`1.5`), counter(`true`), entry(`"up":"true"`), entry(`"up":1`), entry(`"mtu":true`),
		entry(`"size":-1`), entry(`"size":"x"`), entry(`"size":1.5`), entry(`"load":"x"`), entry(`"load":true`)} {
		if _, err := kit.Build(stateRoot, []byte(doc)); !errors.Is(err, kit.ErrBadValue) {
			t.Errorf("%s: err = %v, want kit.ErrBadValue", doc, err)
		}
	}
	up := statePath(t, kit.Elem{Name: "test-oper"}, kit.Elem{Name: "item", Keys: map[string]string{"name": "a"}}, kit.Elem{Name: "up"})
	if _, err := kit.ParseScalar(up, "true"); err != nil {
		t.Errorf("kit.ParseScalar true: %v", err)
	}
	if _, err := kit.ParseScalar(up, "yes"); !errors.Is(err, kit.ErrBadValue) {
		t.Errorf("kit.ParseScalar yes: err = %v", err)
	}
}

func TestBuild(t *testing.T) {
	for _, doc := range []string{
		`{"test-oper":{"nope":1}}`,
		`{"other":{}}`,
		`{"vyos:test-oper":{}}`,
		`{"test-oper":{}`,
		`[]`,
	} {
		if _, err := kit.Build(stateRoot, []byte(doc)); err == nil {
			t.Errorf("%s: no error", doc)
		}
	}
	tree, err := kit.Build(stateRoot, []byte(`{"vyos-test-oper:test-oper":{}}`))
	if err != nil || len(tree.Children()) != 0 {
		t.Errorf("empty: %v, %v", tree, err)
	}
}

func TestLeavesCounter(t *testing.T) {
	old, err := kit.Build(stateRoot, []byte(`{"test-oper":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	tree, err := kit.Build(stateRoot, []byte(stateDoc))
	if err != nil {
		t.Fatal(err)
	}
	updates, _ := kit.Leaves(old, tree, statePath(t, kit.Elem{Name: "test-oper"}))
	got := map[string]string{}
	for _, u := range updates {
		got[pathText(u.Path)] = string(kit.JSON(u.Node, true))
	}
	for path, want := range map[string]string{
		"/test-oper/item[name=a]/counters/rx-bytes": `"18446744073709551615"`,
		"/test-oper/item[name=a]/up":                `true`,
		"/test-oper/item[name=a]/name":              `"a"`,
	} {
		if got[path] != want {
			t.Errorf("%s = %s, want %s", path, got[path], want)
		}
	}
}
