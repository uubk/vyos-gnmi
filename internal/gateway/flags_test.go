package gateway

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	kitaccess "github.com/uubk/gnxi-kit/access"
	data "github.com/uubk/gnxi-kit/tree"
	"github.com/uubk/vyos-gnmi/fleet"
)

func TestFlags(t *testing.T) {
	const key = "secret-key-4d1e"
	// places are -settings and -secrets of a targets file that states
	// defaults, "" for none, and the API keys by router.
	places := func(defaults, targets string, keys map[string]string) []string {
		t.Helper()
		settings, secrets := t.TempDir(), t.TempDir()
		doc := `"target":[` + targets + `]`
		if defaults != "" {
			doc = `"defaults":` + defaults + `,` + doc
		}
		if err := os.WriteFile(filepath.Join(settings, targetsKey), []byte(`{"gateway":{`+doc+`}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for target, key := range keys {
			if err := os.WriteFile(filepath.Join(secrets, fleet.APIKeyPrefix+target), []byte(key+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return []string{"-settings", settings, "-secrets", secrets}
	}
	one := `{"name":"core-1","address":"https://192.0.2.1"}`
	two := `{"name":"edge_2.x","address":"http://192.0.2.2","tls-insecure":true}`
	keys := map[string]string{"core-1": key, "edge_2.x": "k2"}
	router := places("", one+`,`+two, keys)
	cases := []struct {
		name string
		args []string
		want string // part of the error, "" for success
	}{
		{"insecure", append([]string{"-insecure"}, router...), ""},
		{"no places", []string{"-insecure"}, "no routers"},
		{"no secrets", []string{"-insecure", "-settings", router[1]}, "no routers"},
		{"missing targets file", []string{"-insecure", "-settings", t.TempDir(), "-secrets", t.TempDir()}, targetsKey},
		{"targets file cut short", append([]string{"-insecure"}, places("", one+`]}`, keys)...), "-settings"},
		{"unknown field", append([]string{"-insecure"}, places("", `{"name":"core-1","address":"https://192.0.2.1","user":"x"}`, keys)...), "user"},
		{"unknown member of the defaults", append([]string{"-insecure"}, places(`{"user":"x"}`, one, keys)...), "user"},
		{"a name in the defaults", append([]string{"-insecure"}, places(`{"name":"core-1"}`, one, keys)...), "name"},
		{"no target yet", append([]string{"-insecure"}, places("", ``, nil)...), ""},
		{"no name", append([]string{"-insecure"}, places("", `{"address":"https://192.0.2.1"}`, nil)...), "needs its key name"},
		{"name with a space", append([]string{"-insecure"}, places("", `{"name":"a b","address":"https://192.0.2.1"}`, map[string]string{"a b": "k"})...), "name of target 1"},
		{"name twice", append([]string{"-insecure"}, places("", one+`,`+one, keys)...), "the entry core-1 twice"},
		{"address without scheme", append([]string{"-insecure"}, places("", `{"name":"core-1","address":"192.0.2.1"}`, keys)...), "address of core-1"},
		{"no key", append([]string{"-insecure"}, places("", one, nil)...), "api-key.core-1"},
		{"empty key", append([]string{"-insecure"}, places("", one, map[string]string{"core-1": ""})...), "is empty"},
		{"key in the settings", append([]string{"-insecure"}, places("", `{"name":"core-1","address":"https://192.0.2.1","api-key":"`+key+`"}`, keys)...), "states an API key"},
		{"a key in the defaults of the settings", append([]string{"-insecure"}, places(`{"api-key":"`+key+`"}`, one, keys)...), "defaults has no member api-key"},
		{"guard with seconds", append([]string{"-insecure"}, places(`{"guard":"90s"}`, one, keys)...), "defaults: guard takes a duration of whole minutes"},
		{"negative guard", append([]string{"-insecure"}, places(`{"guard":"-1m"}`, one, keys)...), "whole minutes"},
		{"guard off", append([]string{"-insecure"}, places(`{"guard":"0"}`, one, keys)...), ""},
		{"reread zero", append([]string{"-insecure"}, places(`{"reread":"0"}`, one, keys)...), "defaults: reread takes a duration above 0"},
		{"a reread of a target", append([]string{"-insecure"}, places("", `{"name":"core-1","address":"https://192.0.2.1","reread":"0"}`, keys)...), `the target "core-1": reread takes a duration above 0`},
		{"state poll off", append([]string{"-insecure"}, places(`{"state-poll":"0"}`, one, keys)...), ""},
		{"state poll of a second", append([]string{"-insecure"}, places(`{"state-poll":"1s"}`, one, keys)...), ""},
		{"state poll below a second", append([]string{"-insecure"}, places(`{"state-poll":"500ms"}`, one, keys)...), "state-poll takes a duration of at least 1s"},
		{"negative state poll", append([]string{"-insecure"}, places(`{"state-poll":"-1s"}`, one, keys)...), "state-poll takes a duration of at least 1s"},
		{"no routing table", append([]string{"-insecure"}, places(`{"state-max-routes":0}`, one, keys)...), ""},
		{"negative route limit", append([]string{"-insecure"}, places(`{"state-max-routes":-1}`, one, keys)...), "state-max-routes"},
		{"no BGP table", append([]string{"-insecure"}, places(`{"state-max-bgp-prefixes":0}`, one, keys)...), ""},
		{"negative BGP prefix limit", append([]string{"-insecure"}, places(`{"state-max-bgp-prefixes":-1}`, one, keys)...), "state-max-bgp-prefixes"},
		{"save off", append([]string{"-insecure"}, places(`{"save":false}`, one, keys)...), ""},
		{"allow reboot", append([]string{"-insecure"}, places(`{"allow-reboot":true}`, one, keys)...), ""},
		{"a save of text", append([]string{"-insecure"}, places(`{"save":"false"}`, one, keys)...), "save takes true or false"},
		{"argument", append([]string{"-insecure", "extra"}, router...), "extra"},
		{"unknown flag", []string{"-nonsense"}, "nonsense"},
		{"a removed flag", append([]string{"-insecure", "-guard", "0"}, router...), "-guard"},
		{"gNOI is always served", append([]string{"-insecure", "-gnoi"}, router...), "-gnoi"},
		{"gNSI is always served", append([]string{"-insecure", "-gnsi"}, router...), "-gnsi"},
	}
	for _, c := range cases {
		o, err := parseFlags(t.Context(), c.args, &bytes.Buffer{})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want it to name %q", c.name, err, c.want)
		case err != nil && strings.Contains(err.Error(), key):
			t.Errorf("%s: the key is in the error: %v", c.name, err)
		}
		builtin := fleet.Target{Name: "core-1", Address: "https://192.0.2.1", APIKey: key, Save: true, Reread: 5 * time.Minute, Guard: 2,
			StatePoll: 10 * time.Second, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}
		switch c.name {
		case "insecure":
			want := []fleet.Target{builtin, {Name: "edge_2.x", Address: "http://192.0.2.2", APIKey: "k2", TLSInsecure: true, Save: true,
				Reread: 5 * time.Minute, Guard: 2, StatePoll: 10 * time.Second, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}}
			if !slices.Equal(o.targets.inForce, want) || o.places.Listen != kitaccess.DefaultListen {
				t.Errorf("defaults: %+v %+v", o.targets.inForce, o.places)
			}
		case "guard off":
			if o.targets.inForce[0].Guard != 0 {
				t.Errorf("guard: %d, want 0", o.targets.inForce[0].Guard)
			}
		case "state poll off":
			if o.targets.inForce[0].StatePoll != 0 {
				t.Errorf("state-poll: %v, want 0", o.targets.inForce[0].StatePoll)
			}
		case "save off":
			if o.targets.inForce[0].Save {
				t.Error("save is on")
			}
		case "allow reboot":
			if !o.targets.inForce[0].AllowReboot {
				t.Error("allow-reboot is off")
			}
		}
	}
}

// The settings file has the shared gateway name.
func TestGatewaySettingsFile(t *testing.T) {
	if targetsKey != "gateway.json" {
		t.Errorf("settings file = %q, want gateway.json", targetsKey)
	}
}

// A target states a member of its own over one of the defaults.
func TestFlagsOfTarget(t *testing.T) {
	settings, secrets := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(settings, targetsKey), []byte(`{"gateway":{"defaults":{"reread":"1m","state-poll":"0"},
		"target":[{"name":"core-1","address":"https://192.0.2.1","reread":"2m","guard":"0"},{"name":"edge","address":"https://192.0.2.2"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"core-1", "edge"} {
		if err := os.WriteFile(filepath.Join(secrets, fleet.APIKeyPrefix+name), []byte("k\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o, err := parseFlags(t.Context(), []string{"-insecure", "-settings", settings, "-secrets", secrets}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	want := []fleet.Target{
		{Name: "core-1", Address: "https://192.0.2.1", APIKey: "k", Save: true, Reread: 2 * time.Minute, Guard: 0, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"},
		{Name: "edge", Address: "https://192.0.2.2", APIKey: "k", Save: true, Reread: time.Minute, Guard: 2, StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"},
	}
	if err != nil || !slices.Equal(o.targets.inForce, want) {
		t.Errorf("targets = %+v %v, want %+v", o.targets.inForce, err, want)
	}
	tree, err := fleet.Tree(o.targets.doc)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data.JSON(tree, false)); got != `{"defaults":{"reread":"1m","state-poll":"0"},"target":[{"name":"core-1","address":"https://192.0.2.1","api-key":"redacted","reread":"2m","guard":"0"},{"name":"edge","address":"https://192.0.2.2","api-key":"redacted"}]}` {
		t.Errorf("the tree of the targets: %s", got)
	}
}
