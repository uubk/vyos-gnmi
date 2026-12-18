package data

import (
	"os"
	"reflect"
	"strings"
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"

	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

var pinned = vyos.Pinned().Root

func mustTree(t testing.TB, vyos string) *kit.Node {
	t.Helper()
	tree, unknown, err := FromVyOS(pinned, []byte(vyos))
	if err != nil {
		t.Fatal(err)
	}
	if len(unknown) > 0 {
		t.Fatalf("unknown paths %v", unknown)
	}
	return tree
}

func TestFromVyOS(t *testing.T) {
	raw, err := os.ReadFile("testdata/lab-config.json")
	if err != nil {
		t.Fatal(err)
	}
	tree, unknown, err := FromVyOS(pinned, raw)
	if err != nil || len(unknown) > 0 {
		t.Fatalf("err %v, unknown %v", err, unknown)
	}
	want, err := os.ReadFile("testdata/lab-config.gnmi.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(kit.RootJSON(tree, false)); got != strings.TrimSpace(string(want)) {
		t.Errorf("kit.RootJSON differs from testdata/lab-config.gnmi.json:\n%s", got)
	}
}

func TestFromVyOSUnknown(t *testing.T) {
	tree, unknown, err := FromVyOS(pinned, []byte(`{"interfaces":{"ethernet":{"eth0":{"mtu":"7","frobnicate":"x","description":"up"}}},"newthing":{"a":"b"}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"interfaces", "ethernet", "eth0", "mtu"}, {"interfaces", "ethernet", "eth0", "frobnicate"}, {"newthing"}}
	if !reflect.DeepEqual(unknown, want) {
		t.Errorf("unknown = %v, want %v", unknown, want)
	}
	if got, want := string(kit.RootJSON(tree, false)), `{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","description":"up"}]}}}`; got != want {
		t.Errorf("tree = %s", got)
	}
}

func TestFromVyOSShapes(t *testing.T) {
	odd := "a b \"c\" #d\nü"
	cases := []struct{ name, in, want string }{
		{"multi as string", `{"interfaces":{"ethernet":{"eth0":{"address":"dhcp"}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","address":["dhcp"]}]}}}`},
		{"multi as array", `{"interfaces":{"ethernet":{"eth0":{"address":["10.0.0.1/24","dhcp"]}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","address":["10.0.0.1/24","dhcp"]}]}}}`},
		{"flag", `{"interfaces":{"ethernet":{"eth0":{"disable":{}}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","disable":[null]}]}}}`},
		{"empty container", `{"service":{"ssh":{}}}`, `{"vyos":{"service":{"ssh":{}}}}`},
		{"empty entry", `{"interfaces":{"ethernet":{"eth1":{}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth1"}]}}}`},
		{"number", `{"interfaces":{"ethernet":{"eth0":{"mtu":"1500"}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth0","mtu":1500}]}}}`},
		{"entry order kept", `{"interfaces":{"ethernet":{"eth2":{},"eth0":{}}}}`, `{"vyos":{"interfaces":{"ethernet":[{"name":"eth2"},{"name":"eth0"}]}}}`},
		{"children in schema order", `{"system":{"host-name":"r","domain-name":"d"}}`, `{"vyos":{"system":{"domain-name":"d","host-name":"r"}}}`},
		{"renamed node", `{"interfaces":{"tunnel":{"tun0":{"6rd-prefix":"2001:db8::/32"}}}}`, `{"vyos":{"interfaces":{"tunnel":[{"name":"tun0","_6rd-prefix":"2001:db8::/32"}]}}}`},
		{"empty document", `{}`, `{"vyos":{}}`},
	}
	for _, c := range cases {
		if got := string(kit.RootJSON(mustTree(t, c.in), false)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	tree := mustTree(t, `{"interfaces":{"ethernet":{"eth0":{"description":"a b \"c\" #d\nü"}}}}`)
	n, ok := kit.Lookup(tree, mustPath(t, "/vyos/interfaces/ethernet[name=eth0]/description"))
	if !ok || len(n.Values()) != 1 || n.Values()[0] != odd {
		t.Errorf("odd value = %q", n.Values())
	}
	for _, bad := range []string{``, `{`, `[]`, `"x"`, `{"interfaces":`} {
		if _, _, err := FromVyOS(pinned, []byte(bad)); err == nil {
			t.Errorf("FromVyOS(%q): no error", bad)
		}
	}
	// A value of the wrong shape is left out like an unknown node.
	_, unknown, err := FromVyOS(pinned, []byte(`{"system":{"host-name":{"x":"y"}},"service":"on"}`))
	if err != nil || !reflect.DeepEqual(unknown, [][]string{{"system", "host-name"}, {"service"}}) {
		t.Errorf("wrong shapes: unknown %v, err %v", unknown, err)
	}
}
