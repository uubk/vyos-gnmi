package defs

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

func TestLoad(t *testing.T) {
	root, err := Load("testdata/ok")
	if err != nil {
		t.Fatal(err)
	}
	if root.Name != vyos.Top || root.Kind != schema.Container || root.NativeName != "" {
		t.Errorf("root = %+v", root)
	}
	ifs := root.Child("interfaces")
	if ifs == nil || ifs.Help != "Network interfaces" {
		t.Fatalf("interfaces = %+v", ifs)
	}
	eth := ifs.Child("ethernet")
	if eth == nil || eth.Kind != schema.List || eth.Keys[0] != "name" || eth.Help != "Ethernet interface" {
		t.Fatalf("ethernet = %+v", eth)
	}
	mtu := eth.Child("mtu")
	if want := (schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 68, Max: 16000}}}); mtu == nil || !reflect.DeepEqual(mtu.Type, want) || mtu.Defaults[0] != "9000" || mtu.Help != "MTU" || mtu.Kind != schema.Leaf {
		t.Errorf("mtu = %+v", mtu)
	}
	if n := eth.Child("address"); n == nil || n.Kind != schema.LeafList {
		t.Errorf("address = %+v", n)
	}
	if n := eth.Child("disable"); n == nil || n.Kind != schema.Flag {
		t.Errorf("disable = %+v", n)
	}
	if n := eth.Child("_6rd-prefix"); n == nil || n.NativeName != "6rd-prefix" {
		t.Errorf("_6rd-prefix = %+v", n)
	}
	if eth.Child("description") == nil {
		t.Error("description from the include is missing")
	}
	duplex := eth.Child("duplex")
	if duplex == nil || !reflect.DeepEqual(duplex.Type, schema.Type{Base: schema.Enum, Enum: []string{"auto", "half", "full"}}) || duplex.Defaults[0] != "auto" {
		t.Errorf("duplex = %+v", duplex)
	}
	protocols := root.Child("protocols")
	if protocols.Child("eigrp") != nil || protocols.Child("static") == nil {
		t.Error("protocols: eigrp is kept or static is lost")
	}
	if table := protocols.Child("static").Child("table"); table.Keys[0] != "tag" {
		t.Errorf("key of a list with a child called name = %q", table.Keys[0])
	}
	vrfProtocols := root.Child("vrf").Child("name").Child("protocols")
	if vrfProtocols.Child("eigrp") != nil || vrfProtocols.Child("bgp") == nil {
		t.Error("vrf protocols: eigrp is kept or bgp is lost")
	}
	radius := root.Child("vpn").Child("ipsec").Child("remote-access").Child("radius")
	if radius.Child("source-address") != nil || radius.Child("nas-identifier") == nil {
		t.Error("radius: source-address is kept or nas-identifier is lost")
	}
	// Bind panics when children are not sorted.
	vyos.Configuration(vyos.Pin{}, root).Bind()
}

func TestLoadErrors(t *testing.T) {
	cases := []struct{ dir, want string }{
		{"badname", "top a b"},
		{"clash", "_6x"},
		{"keys", "top t"},
		{"missing-include", "nope.xml.i"},
		{"include-cycle", "loop.xml.i: includes itself"},
		{"does-not-exist", "does-not-exist"},
	}
	for _, c := range cases {
		_, err := Load(filepath.Join("testdata", c.dir))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to name %q", c.dir, err, c.want)
		}
	}
}

func TestTypes(t *testing.T) {
	numeric := func(arg string) string { return fmt.Sprintf(`<validator name="numeric" argument="%s"/>`, arg) }
	str := schema.Type{}
	cases := []struct {
		name        string
		constraints string
		extra       string
		def         string
		want        schema.Type
	}{
		{"none", "", "", "", str},
		{"range", numeric("--range 1-10"), "", "", schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 1, Max: 10}}}},
		{"two ranges", numeric("--range 1-10 --range 20-30"), "", "", schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 1, Max: 10}, {Min: 20, Max: 30}}}},
		{"two numeric", numeric("--range 1-10") + numeric("--range 20-30"), "", "", schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 1, Max: 10}, {Min: 20, Max: 30}}}},
		{"other flag", numeric("--allow-range --range 1-10"), "", "", str},
		{"no range", numeric("--non-negative"), "", "", str},
		{"too large", numeric("--range 0-4294967296"), "", "", str},
		{"negative", numeric("--range -5-5"), "", "", str},
		{"float", numeric("--range 0.5-1.5"), "", "", str},
		{"regex class", `<regex>[a-z]+</regex>`, "", "", str},
		{"regex choice", `<regex>(a|b-c|d_e)</regex>`, "", "", schema.Type{Base: schema.Enum, Enum: []string{"a", "b-c", "d_e"}}},
		{"regex choice with space", `<regex>(a|b c)</regex>`, "", "", str},
		{"regex choice with dot", `<regex>(a|b.c)</regex>`, "", "", str},
		{"regex choice nested", `<regex>(a|(b|c))</regex>`, "", "", str},
		{"two regex", `<regex>(a|b)</regex><regex>(c|d)</regex>`, "", "", str},
		{"numeric and regex", numeric("--range 1-10") + `<regex>(auto)</regex>`, "", "", str},
		{"ipv4-prefix", `<validator name="ipv4-prefix"/>`, "", "", schema.Type{Base: schema.IPv4Prefix}},
		{"ipv4-address", `<validator name="ipv4-address"/>`, "", "", schema.Type{Base: schema.IPv4Address}},
		{"ipv6-address", `<validator name="ipv6-address"/>`, "", "", schema.Type{Base: schema.IPv6Address}},
		{"ip-address", `<validator name="ip-address"/>`, "", "", schema.Type{Base: schema.IPAddress}},
		{"ipv6-prefix", `<validator name="ipv6-prefix"/>`, "", "", schema.Type{Base: schema.IPv6Prefix}},
		{"ip-prefix", `<validator name="ip-prefix"/>`, "", "", schema.Type{Base: schema.IPPrefix}},
		{"mac-address", `<validator name="mac-address"/>`, "", "", schema.Type{Base: schema.MACAddress}},
		{"validator with argument", `<validator name="ipv4-address" argument="--x"/>`, "", "", str},
		{"two validators", `<validator name="ipv4-address"/><validator name="ipv6-address"/>`, "", "", str},
		{"unknown validator", `<validator name="fqdn"/>`, "", "", str},
		{"constraint group", numeric("--range 1-10"), `<constraintGroup><regex>x</regex></constraintGroup>`, "", str},
		{"default outside type", numeric("--range 1-10"), "", "none", str},
		{"default inside type", numeric("--range 1-10"), "", "5", schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 1, Max: 10}}}},
	}
	for _, c := range cases {
		dir := t.TempDir()
		constraint := ""
		if c.constraints != "" {
			constraint = "<constraint>" + c.constraints + "</constraint>"
		}
		def := ""
		if c.def != "" {
			def = "<defaultValue>" + c.def + "</defaultValue>"
		}
		doc := `<?xml version="1.0"?><interfaceDefinition><node name="top"><children><leafNode name="leaf"><properties><help>x</help>` +
			constraint + c.extra + `</properties>` + def + `</leafNode></children></node></interfaceDefinition>`
		if err := os.WriteFile(filepath.Join(dir, "a.xml.in"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		root, err := Load(dir)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := root.Child("top").Child("leaf").Type; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: type = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestSecrets(t *testing.T) {
	cases := []struct {
		path   string
		secret bool
	}{
		{"system login user authentication encrypted-password", true},
		{"interfaces wireguard private-key", true},
		{"interfaces wireguard peer preshared-key", true},
		{"interfaces wireguard peer public-key", false},
		{"pki key-pair private key", true},
		{"service https api keys id key", true},
		{"system login radius server key", true},
		{"service dhcp-server dynamic-dns-update tsig-key secret", true},
		{"pki key-pair public key", false},
		{"pki certificate certificate", false},
		{"interfaces tunnel parameters ip key", false},
		{"vpn ipsec authentication psk secret-type", false},
		{"key", false},
	}
	for _, c := range cases {
		names := strings.Fields(c.path)
		doc := `<leafNode name="` + names[len(names)-1] + `"><properties><help>x</help></properties></leafNode>`
		for i := len(names) - 2; i >= 0; i-- {
			doc = `<node name="` + names[i] + `"><children>` + doc + `</children></node>`
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.xml.in"), []byte(`<?xml version="1.0"?><interfaceDefinition>`+doc+`</interfaceDefinition>`), 0o644); err != nil {
			t.Fatal(err)
		}
		root, err := Load(dir)
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		n := root
		for _, name := range names {
			n = n.Child(name)
		}
		if n.Secret != c.secret {
			t.Errorf("%s: secret = %v, want %v", c.path, n.Secret, c.secret)
		}
	}
}
