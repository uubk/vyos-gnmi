package state

import (
	"context"
	"strings"
	"testing"
)

const lldpQuery = "ShowNeighborsLldp"

func TestLLDPOne(t *testing.T) {
	tree := readArea(t, lldp(), (&stubQuerier{}).set(lldpQuery, "", recorded(t, "lldp-one.json", lldpQuery)), nil)
	golden(t, tree, "lldp-one.gnmi.json")
}

func TestLLDPTwo(t *testing.T) {
	tree := readArea(t, lldp(), (&stubQuerier{}).set(lldpQuery, "", recorded(t, "lldp-two.json", lldpQuery)), nil)
	golden(t, tree, "lldp-two.gnmi.json")
	for _, name := range []string{"lab1", "lab2", "lab3"} {
		if got := value(t, tree, statePath(lldpSchema, "interface=eth1", "neighbor="+name, "port-descr")...); got != `"eth1"` {
			t.Errorf("neighbour %s: port-descr = %s", name, got)
		}
	}
}

// neighbour is a neighbour as lldpd writes it, with the chassis given.
func neighbour(chassis string) string {
	return `{"via":"LLDP","rid":"1","age":"0 day, 00:00:10","chassis":` + chassis + `,"port":{"id":{"type":"ifname","value":"ge-0/0/1"},"descr":"uplink","ttl":"120"}}`
}

func named(name string) string {
	return neighbour(`{"` + name + `":{"id":{"type":"mac","value":"00:00:5e:00:53:01"},"descr":"a switch"}}`)
}

// served is how a neighbour named name is served.
func served(name string) string {
	return `{"name":"` + name + `","age":"0 day, 00:00:10","chassis-descr":"a switch","chassis-id":"00:00:5e:00:53:01","chassis-id-type":"mac",` + servedPort
}

const servedPort = `"port-descr":"uplink","port-id":"ge-0/0/1","port-id-type":"ifname","port-ttl":"120","rid":"1","via":"LLDP"}`

func lldpTree(interfaces string) string {
	if interfaces == "" {
		return `{"lldp-oper":{}}`
	}
	return `{"lldp-oper":{"interface":[` + interfaces + `]}}`
}

func TestLLDPShapes(t *testing.T) {
	bare := `{"age":"0 day, 00:00:10",` + servedPort
	cases := []struct {
		name, answer, want string
		skipped            []string
	}{
		{"neighbour as object",
			`{"lldp":{"interface":{"eth0":` + named("sw1") + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[` + served("sw1") + `]}`), nil},
		{"neighbours as list below the interface",
			`{"lldp":{"interface":{"eth0":[` + named("sw1") + `,` + named("sw2") + `]}}}`,
			lldpTree(`{"name":"eth0","neighbor":[` + served("sw1") + `,` + served("sw2") + `]}`), nil},
		{"interfaces as list of single-key objects",
			`{"lldp":{"interface":[{"eth1":` + named("sw1") + `},{"eth0":` + named("sw2") + `},{"eth1":` + named("sw3") + `}]}}`,
			lldpTree(`{"name":"eth1","neighbor":[` + served("sw1") + `,` + served("sw3") + `]},{"name":"eth0","neighbor":[` + served("sw2") + `]}`), nil},
		{"interfaces of an object in order of their names",
			`{"lldp":{"interface":{"eth1":` + named("sw1") + `,"eth0":` + named("sw2") + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[` + served("sw2") + `]},{"name":"eth1","neighbor":[` + served("sw1") + `]}`), nil},
		{"capability as object, management address as string",
			`{"lldp":{"interface":{"eth0":` + neighbour(`{"sw1":{"mgmt_ip":"192.0.2.1","capability":{"type":"Router","enabled":true}}}`) + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"sw1","age":"0 day, 00:00:10","capability":[{"type":"Router","enabled":true}],"mgmt-ip":["192.0.2.1"],` + servedPort + `]}`), nil},
		{"capability as list, management addresses as list",
			`{"lldp":{"interface":{"eth0":` + neighbour(`{"sw1":{"mgmt_ip":["192.0.2.1","2001:db8::1"],"capability":[{"type":"Bridge","enabled":false},{"type":"Router","enabled":true}]}}`) + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"sw1","age":"0 day, 00:00:10","capability":[{"type":"Bridge","enabled":false},{"type":"Router","enabled":true}],"mgmt-ip":["192.0.2.1","2001:db8::1"],` + servedPort + `]}`), nil},
		{"chassis as list",
			`{"lldp":{"interface":{"eth0":` + neighbour(`[{"sw1":{"descr":"a switch"}}]`) + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"sw1","age":"0 day, 00:00:10","chassis-descr":"a switch",` + servedPort + `]}`), nil},
		{"no system name: the chassis id",
			`{"lldp":{"interface":{"eth0":` + neighbour(`{"id":{"type":"mac","value":"00:00:5e:00:53:02"},"descr":"a phone"}`) + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"00:00:5e:00:53:02","age":"0 day, 00:00:10","chassis-descr":"a phone","chassis-id":"00:00:5e:00:53:02","chassis-id-type":"mac",` + servedPort + `]}`), nil},
		{"a system named id",
			`{"lldp":{"interface":{"eth0":` + neighbour(`{"id":{"id":{"type":"mac","value":"00:00:5e:00:53:02"}}}`) + `}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"id","age":"0 day, 00:00:10","chassis-id":"00:00:5e:00:53:02","chassis-id-type":"mac",` + servedPort + `]}`), nil},
		{"neither name nor id",
			`{"lldp":{"interface":[{"eth0":` + neighbour(`{}`) + `},{"eth0":{"via":"LLDP"}},{"eth1":` + neighbour(`{"descr":"x"}`) + `}]}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"unknown-1",` + bare[1:] + `,{"name":"unknown-2","via":"LLDP"}]},{"name":"eth1","neighbor":[{"name":"unknown-1","age":"0 day, 00:00:10","chassis-descr":"x",` + servedPort + `]}`), nil},
		{"the same name twice",
			`{"lldp":{"interface":{"eth0":[` + named("sw") + `,` + named("sw") + `,` + named("sw") + `,` + named("sw-2") + `]}}}`,
			lldpTree(`{"name":"eth0","neighbor":[` + served("sw") + `,` + served("sw-2") + `,` + served("sw-3") + `,` + served("sw-2-2") + `]}`), nil},
		{"values of other types",
			`{"lldp":{"interface":{"eth0":{"rid":3,"age":null,"chassis":{"sw1":{"mgmt_ip":[1],"capability":[{"type":"Router","enabled":"yes"},{"enabled":true},{"type":"Router","enabled":true}]}},"port":{"ttl":120,"id":"x"}}}}}`,
			lldpTree(`{"name":"eth0","neighbor":[{"name":"sw1","capability":[{"type":"Router"}],"port-ttl":"120","rid":"3"}]}`),
			[]string{"interface eth0 neighbor sw1 mgmt-ip", "interface eth0 neighbor sw1 capability Router enabled", "interface eth0 neighbor sw1 capability without type", "interface eth0 neighbor sw1 capability Router (again)"}},
		{"an interface without name",
			`{"lldp":{"interface":[{"":` + named("sw1") + `},{"eth0":` + named("sw2") + `}]}}`,
			lldpTree(`{"name":"eth0","neighbor":[` + served("sw2") + `]}`), []string{"interface without name"}},
		{"an interface without neighbours", `{"lldp":{"interface":{"eth0":[],"eth1":null}}}`, lldpTree(""), nil},
		{"no interfaces", `{"lldp":{"interface":{}}}`, lldpTree(""), nil},
		{"no interface member", `{"lldp":{}}`, lldpTree(""), nil},
		{"empty answer", `{}`, lldpTree(""), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := readArea(t, lldp(), (&stubQuerier{}).set(lldpQuery, "", c.answer), nil, c.skipped...)
			if got := plain(tree); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
	for _, answer := range []string{`[]`, `"x"`, `null`, `{"lldp":[]}`} {
		_, _, err := lldp().Read(context.Background(), (&stubQuerier{}).set(lldpQuery, "", answer), nil)
		if err == nil || !strings.Contains(err.Error(), lldpQuery) {
			t.Errorf("%s: err = %v", answer, err)
		}
	}
}
