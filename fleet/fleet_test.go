package fleet_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/fleet"
)

const (
	one = "https://192.0.2.1"
	two = "http://192.0.2.2"
)

func s(v string) *string { return &v }
func b(v bool) *bool     { return &v }
func n(v uint32) *uint32 { return &v }

// entry is a target with the key, "" for none.
func entry(name, address, key string, m fleet.Members) fleet.Entry {
	e := fleet.Entry{Name: name, Address: address, Members: m}
	if key != "" {
		e.APIKey = &key
	}
	return e
}

// same tells whether a and b have the same JSON.
func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// builtin is a target whose members are neither the defaults' nor its own.
func builtin(name, address, key string) fleet.Target {
	return fleet.Target{Name: name, Address: address, APIKey: key, Reread: 5 * time.Minute, Save: true, Guard: 2, StatePoll: 10 * time.Second,
		StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}
}

// A router runs with the members its entry states, else those of the
// defaults, else the built-in ones, and with the API key the secrets hold for
// it; a member that does not fit is refused where it is stated.
func TestRouters(t *testing.T) {
	stated := &fleet.Members{TLSInsecure: b(true), Reread: s("1s"), Save: b(false), Guard: s("0"), AllowReboot: b(true), StatePoll: s("0"),
		StateMaxRoutes: n(0), StateMaxBGPPrefixes: n(5), APIKeyID: s("infra")}
	own := fleet.Keys{"a": "key-a", "b": "key-b"}
	cases := []struct {
		name string
		doc  fleet.Doc
		keys fleet.Keys
		want []fleet.Target
		err  string
	}{
		{
			name: "the built-in members",
			doc:  fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}},
			keys: own,
			want: []fleet.Target{builtin("a", one, "key-a")},
		},
		{
			name: "the members of the defaults",
			doc:  fleet.Doc{Defaults: stated, Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}},
			keys: own,
			want: []fleet.Target{{Name: "a", Address: one, APIKey: "key-a", TLSInsecure: true, Reread: time.Second, Guard: 0, AllowReboot: true,
				StateMaxBGPPrefixes: 5, APIKeyID: "infra"}},
		},
		{
			name: "its own over the defaults",
			doc: fleet.Doc{Defaults: &fleet.Members{Reread: s("1s"), StatePoll: s("2s")}, Targets: []fleet.Entry{
				entry("a", one, fleet.Redacted, fleet.Members{Reread: s("3s")}),
				entry("b", two, fleet.Redacted, fleet.Members{}),
			}},
			keys: own,
			want: []fleet.Target{{Name: "a", Address: one, APIKey: "key-a", Save: true, Reread: 3 * time.Second, Guard: 2, StatePoll: 2 * time.Second, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"},
				{Name: "b", Address: two, APIKey: "key-b", Save: true, Reread: time.Second, Guard: 2, StatePoll: 2 * time.Second, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}},
		},
		{
			name: "a guard of an hour and a half",
			doc:  fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{Guard: s("1h30m")})}},
			keys: own,
			want: []fleet.Target{{Name: "a", Address: one, APIKey: "key-a", Save: true, Reread: 5 * time.Minute, Guard: 90, StatePoll: 10 * time.Second, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}},
		},
		{name: "no key", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", one, "", fleet.Members{})}}, keys: fleet.Keys{"b": "key-b"},
			err: "a has no api-key: state one in the Set"},
		{name: "a redacted key the secrets hold none for", doc: fleet.Doc{Targets: []fleet.Entry{entry("c", two, fleet.Redacted, fleet.Members{})}}, keys: own,
			err: "c has no api-key: state one in the Set"},
		{name: "guard with seconds in the defaults", doc: fleet.Doc{Defaults: &fleet.Members{Guard: s("90s")}, Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}},
			keys: own, err: `defaults: guard takes a duration of whole minutes, or 0 to turn the guard off, not "90s"`},
		{name: "guard of a target below zero", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{Guard: s("-1m")})}}, keys: own,
			err: `the target "a": guard takes a duration of whole minutes, or 0 to turn the guard off, not "-1m"`},
		{name: "reread zero", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{Reread: s("0")})}}, keys: own,
			err: `the target "a": reread takes a duration above 0, not "0"`},
		{name: "reread of no unit", doc: fleet.Doc{Defaults: &fleet.Members{Reread: s("5")}, Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}}, keys: own,
			err: `defaults: reread takes a duration above 0, not "5"`},
		{name: "state poll below a second", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{StatePoll: s("500ms")})}}, keys: own,
			err: `the target "a": state-poll takes a duration of at least 1s, or 0 to serve no state, not "500ms"`},
		{name: "state poll below zero", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{StatePoll: s("-1s")})}}, keys: own,
			err: `the target "a": state-poll takes a duration of at least 1s, or 0 to serve no state, not "-1s"`},
		{name: "a bad API key entry", doc: fleet.Doc{Defaults: &fleet.Members{APIKeyID: s("my key")}, Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}}, keys: own,
			err: `defaults: api-key-id takes letters, digits, '.', '_' and '-', not "my key"`},
		{name: "a bad name", doc: fleet.Doc{Targets: []fleet.Entry{entry("a b", one, fleet.Redacted, fleet.Members{})}}, keys: own,
			err: "the name of target 1"},
		{name: "an address with a password", doc: fleet.Doc{Targets: []fleet.Entry{entry("a", "https://admin:pw@192.0.2.1", fleet.Redacted, fleet.Members{})}}, keys: own,
			err: "the address of a holds a user or password"},
	}
	for _, c := range cases {
		got, err := c.doc.Routers(c.keys)
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "pw") {
				t.Errorf("%s: %v, want the error to name %q", c.name, err, c.err)
			}
		case err != nil || !slices.Equal(got, c.want):
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
}

// The tree of a doc reads back as the doc; the API key of each target reads as
// redacted, and the targets file holds none of them.
func TestTree(t *testing.T) {
	doc := fleet.Doc{
		Defaults: &fleet.Members{TLSInsecure: b(true), Reread: s("2s")},
		Targets: []fleet.Entry{
			entry("a", one, fleet.Redacted, fleet.Members{}),
			entry("b", two, fleet.Redacted, fleet.Members{TLSInsecure: b(false), StateMaxRoutes: n(3)}),
		},
	}
	// given is the doc as a Set states it, with the keys it sends.
	given := fleet.Doc{
		Defaults: doc.Defaults,
		Targets: []fleet.Entry{
			entry("a", one, "new-a", fleet.Members{}),
			entry("b", two, fleet.Redacted, fleet.Members{TLSInsecure: b(false), StateMaxRoutes: n(3)}),
		},
	}
	if got := given.Redacted(); !same(got, doc) {
		t.Errorf("Redacted = %s, want %s", text(got), text(doc))
	}
	tree, err := fleet.Tree(doc)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"defaults":{"tls-insecure":true,"reread":"2s"},"target":[{"name":"a","address":"https://192.0.2.1","api-key":"redacted"},` +
		`{"name":"b","address":"http://192.0.2.2","api-key":"redacted","tls-insecure":false,"state-max-routes":3}]}`
	if got := string(data.JSON(tree, false)); strings.Contains(got, "key-") || got != want {
		t.Errorf("the tree of the targets:\n%s\nwant\n%s", got, want)
	}
	if read, err := fleet.Read(tree); err != nil || !same(read, doc) {
		t.Errorf("Read = %s, %v, want %s", text(read), err, text(doc))
	}
	raw, err := fleet.FileJSON(doc)
	if err != nil || string(raw) != `{"gateway":{"defaults":{"tls-insecure":true,"reread":"2s"},"target":[{"name":"a","address":"https://192.0.2.1"},`+
		`{"name":"b","address":"http://192.0.2.2","tls-insecure":false,"state-max-routes":3}]}}` {
		t.Errorf("FileJSON = %s, %v", raw, err)
	}
	if strings.Contains(string(raw), "key-") {
		t.Errorf("the targets file holds a key: %s", raw)
	}
	if got, err := fleet.ParseFile(raw); err != nil || !same(got, fleet.Doc{Defaults: doc.Defaults, Targets: []fleet.Entry{
		entry("a", one, "", fleet.Members{}),
		entry("b", two, "", fleet.Members{TLSInsecure: b(false), StateMaxRoutes: n(3)}),
	}}) {
		t.Errorf("ParseFile = %s, %v", text(got), err)
	}
	for name, file := range map[string]string{
		"a target":                               `{"gateway":{"target":[{"name":"a","address":"https://192.0.2.1","api-key":"key"}]}}`,
		"the defaults, which has no such member": `{"gateway":{"defaults":{"api-key":"key"},"target":[{"name":"a","address":"https://192.0.2.1"}]}}`,
	} {
		if _, err := fleet.ParseFile([]byte(file)); err == nil || !strings.Contains(err.Error(), "api-key") {
			t.Errorf("a key under %s is read: %v", name, err)
		}
	}
}

func text(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestTrustValidation(t *testing.T) {
	pin := `"cert-sha256":"` + strings.Repeat("a1", 32) + `"`
	for _, tc := range []struct {
		name, defaults, target, address, want string
	}{
		{"CA must be PEM", `"ca":"not a certificate"`, "", one, "ca takes"},
		{"pin must be SHA-256 hex", `"cert-sha256":"abcd"`, "", one, "cert-sha256 takes"},
		{"defaults conflict", pin + `,"tls-insecure":true`, "", one, "mutually exclusive"},
		{"inherited conflict", pin, `,"tls-insecure":true`, one, "mutually exclusive"},
		{"HTTP cannot use a pin", pin, "", two, "requires HTTPS"},
		{"target clears inherited pin", pin, `,"cert-sha256":"","tls-insecure":true`, one, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"gateway":{"defaults":{` + tc.defaults + `},"target":[{"name":"a","address":"` + tc.address + `"` + tc.target + `}]}}`
			doc, err := fleet.ParseFile([]byte(raw))
			if err != nil {
				t.Fatal(err)
			}
			err = doc.Check()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("Check: %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMergeTrust(t *testing.T) {
	pin := `"cert-sha256":"` + strings.Repeat("a1", 32) + `"`
	other := `"cert-sha256":"` + strings.Repeat("b2", 32) + `"`
	upper := `"cert-sha256":"` + strings.Repeat("A1", 32) + `"`
	doc := func(t *testing.T, defaults string) fleet.Doc {
		t.Helper()
		raw := `{"gateway":{"defaults":{` + defaults + `},"target":[{"name":"a","address":"` + one + `"}]}}`
		d, err := fleet.ParseFile([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return d.Redacted()
	}
	for _, tc := range []struct {
		name, was, next string
		keep            bool
	}{
		{"same pin in another case", pin, upper, true},
		{"different inherited pin", pin, other, false},
		{"pin removed", pin, "", false},
		{"system trust replaced", "", pin, false},
		{"verification enabled", `"tls-insecure":true`, pin, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, keys, err := fleet.Merge(doc(t, tc.was), fleet.Keys{"a": "key-a"}, doc(t, tc.next))
			if tc.keep && (err != nil || keys["a"] != "key-a") || !tc.keep && err == nil {
				t.Errorf("Merge: got key %t and error %v; want keep %t", keys["a"] != "", err, tc.keep)
			}
		})
	}
}

// A key that reads as redacted stays where it was, as long as the router is
// reached as before; a new one is taken; a target left without one has none.
func TestMerge(t *testing.T) {
	was := fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{})}}
	had := fleet.Keys{"a": "key-a"}
	cases := []struct {
		name   string
		wanted fleet.Doc
		keys   fleet.Keys
		err    string
	}{
		{name: "kept", wanted: was, keys: had},
		{name: "a new key", wanted: fleet.Doc{Targets: []fleet.Entry{entry("a", one, "new-a", fleet.Members{})}}, keys: fleet.Keys{"a": "new-a"}},
		{name: "the key forgone", wanted: fleet.Doc{Targets: []fleet.Entry{entry("a", one, "", fleet.Members{})}}, keys: fleet.Keys{}},
		{name: "a new target with a redacted key", wanted: fleet.Doc{Targets: []fleet.Entry{was.Targets[0], entry("new", two, fleet.Redacted, fleet.Members{})}}, keys: had},
		{name: "the certificate checked more", wanted: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{TLSInsecure: b(false)})}}, keys: had},
		{name: "a router moved with its key", wanted: fleet.Doc{Targets: []fleet.Entry{entry("a", two, fleet.Redacted, fleet.Members{})}},
			err: "the api-key of a is kept only for the router at the same address, with its certificate checked no less: state the key"},
		{name: "the certificate checked less", wanted: fleet.Doc{Targets: []fleet.Entry{entry("a", one, fleet.Redacted, fleet.Members{TLSInsecure: b(true)})}},
			err: "the api-key of a is kept"},
		{name: "the certificate checked less by the defaults", wanted: fleet.Doc{Defaults: &fleet.Members{TLSInsecure: b(true)}, Targets: was.Targets},
			err: "the api-key of a is kept"},
	}
	for _, c := range cases {
		doc, keys, err := fleet.Merge(was, had, c.wanted)
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v, want an error naming %q", c.name, err, c.err)
			}
			continue
		case err != nil:
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !same(keys, c.keys) {
			t.Errorf("%s: keys %s, want %s", c.name, text(keys), text(c.keys))
		}
		// The doc the gateway serves states a key as redacted, and holds none.
		if got := text(doc); strings.Contains(got, "key-a") || strings.Contains(got, "new-a") || !strings.Contains(got, `"api-key":"redacted"`) {
			t.Errorf("%s: the doc served: %s", c.name, got)
		}
		if _, err := doc.Routers(keys); (err == nil) != (len(keys) == len(doc.Targets)) {
			t.Errorf("%s: Routers = %v with the keys %s", c.name, err, text(keys))
		}
	}
}
