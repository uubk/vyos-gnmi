package data

import (
	"testing"

	kit "github.com/uubk/gnxi-kit/v2/tree"
)

func TestLookupJSON(t *testing.T) {
	tree := mustTree(t, `{"interfaces":{"ethernet":{
		"eth0":{"address":["dhcp","10.0.0.1/24"],"mtu":"1500","disable":{},"offload":{"gro":{}},"description":"x \"y\""},
		"eth1":{}}},
		"system":{"host-name":"r1"}}`)
	cases := []struct {
		path string
		ietf bool
		want string
	}{
		{"/vyos/system/host-name", false, `"r1"`},
		{"/vyos/system/host-name", true, `"r1"`},
		{"/vyos/interfaces/ethernet[name=eth0]/mtu", false, `1500`},
		{"/vyos/interfaces/ethernet[name=eth0]/disable", false, `[null]`},
		{"/vyos/interfaces/ethernet[name=eth0]/address", true, `["dhcp","10.0.0.1/24"]`},
		{"/vyos/interfaces/ethernet[name=eth0]/name", false, `"eth0"`},
		{"/vyos/interfaces/ethernet[name=eth0]/description", false, `"x \"y\""`},
		{"/vyos/interfaces/ethernet[name=eth1]", false, `{"name":"eth1"}`},
		{"/vyos/interfaces/ethernet[name=eth0]/offload", true, `{"vyos:gro":[null]}`},
		{"/vyos/interfaces/ethernet", false, `[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]`},
		{"/vyos/interfaces/ethernet", true, `[{"vyos:name":"eth0","vyos:address":["dhcp","10.0.0.1/24"],"vyos:description":"x \"y\"","vyos:disable":[null],"vyos:mtu":1500,"vyos:offload":{"gro":[null]}},{"vyos:name":"eth1"}]`},
		{"/vyos/interfaces", true, `{"vyos:ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]}`},
		{"/vyos", true, `{"vyos:interfaces":{"ethernet":[{"name":"eth0","address":["dhcp","10.0.0.1/24"],"description":"x \"y\"","disable":[null],"mtu":1500,"offload":{"gro":[null]}},{"name":"eth1"}]},"vyos:system":{"host-name":"r1"}}`},
	}
	for _, c := range cases {
		n, ok := kit.Lookup(tree, mustPath(t, c.path))
		if !ok {
			t.Errorf("%s: no data", c.path)
			continue
		}
		if got := string(kit.JSON(n, c.ietf)); got != c.want {
			t.Errorf("%s ietf=%v:\n got %s\nwant %s", c.path, c.ietf, got, c.want)
		}
	}
	for _, absent := range []string{
		"/vyos/interfaces/ethernet[name=eth9]",
		"/vyos/interfaces/ethernet[name=eth9]/name",
		"/vyos/interfaces/ethernet[name=eth1]/mtu",
		"/vyos/interfaces/dummy",
		"/vyos/service",
	} {
		if _, ok := kit.Lookup(tree, mustPath(t, absent)); ok {
			t.Errorf("%s: data found", absent)
		}
	}
	if got, want := string(kit.RootJSON(tree, true)), `{"vyos:vyos":{"interfaces":`; got[:len(want)] != want {
		t.Errorf("kit.RootJSON ietf = %s", got)
	}
	if got := string(kit.RootJSON(kit.Empty(pinned), false)); got != `{"vyos":{}}` {
		t.Errorf("empty = %s", got)
	}
}
