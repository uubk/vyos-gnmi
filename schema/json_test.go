package schema_test

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/internal/schematest"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

func sample() *vyos.Config {
	return vyos.Configuration(vyos.Pin{Version: "2026.11.26-0016-rolling", Commit: "abc"},
		&schema.Node{Name: vyos.Top, Kind: schema.Container, Children: []*schema.Node{
			{Name: "_6to4", NativeName: "6to4", Kind: schema.Flag, Help: "a \"flag\"\nwith two lines"},
			{Name: "eth", NativeName: "eth", Kind: schema.List, Keys: []string{"name"}, Help: "interfaces", Children: []*schema.Node{{Name: "name", Kind: schema.Leaf},
				{Name: "address", NativeName: "address", Kind: schema.LeafList, Type: schema.Type{Base: schema.IPPrefix}},
				{Name: "bytes", NativeName: "bytes", Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64}},
				{Name: "duplex", NativeName: "duplex", Kind: schema.Leaf, Type: schema.Type{Base: schema.Enum, Enum: []string{"auto", "full"}}, Defaults: []string{"auto"}},
				{Name: "key", NativeName: "key", Kind: schema.Leaf, Secret: true},
				{Name: "mac", NativeName: "mac", Kind: schema.Leaf, Type: schema.Type{Base: schema.MACAddress}},
				{Name: "mtu", NativeName: "mtu", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 68, Max: 16000}}}, Defaults: []string{"1500"}},
				{Name: "up", NativeName: "up", Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean}},
				{Name: "v4", NativeName: "v4", Kind: schema.Leaf, Type: schema.Type{Base: schema.IPv4Address}},
				{Name: "v4p", NativeName: "v4p", Kind: schema.Leaf, Type: schema.Type{Base: schema.IPv4Prefix}},
				{Name: "v6", NativeName: "v6", Kind: schema.Leaf, Type: schema.Type{Base: schema.IPv6Address}},
				{Name: "v6p", NativeName: "v6p", Kind: schema.Leaf, Type: schema.Type{Base: schema.IPv6Prefix}},
				{Name: "vip", NativeName: "vip", Kind: schema.Leaf, Type: schema.Type{Base: schema.IPAddress}},
			}},
			{Name: "service", NativeName: "service", Kind: schema.Container, Children: []*schema.Node{
				{Name: "name", NativeName: "name", Kind: schema.Leaf},
			}},
		}})
}

func TestBind(t *testing.T) {
	var check func(n *schema.Node)
	check = func(n *schema.Node) {
		if n.Module != "vyos-test-oper" {
			t.Errorf("%s: module %q", n.Name, n.Module)
		}
		for _, c := range n.Children {
			check(c)
		}
	}
	check(schematest.State().Root)
	if s := sample(); s.Root.Module != "" || s.Bind().Root.Child("eth").Child("mtu").Module != vyos.Module {
		t.Error("the configuration is not bound to its module by Bind alone")
	}
}

func TestBindUnsorted(t *testing.T) {
	children := func() []*schema.Node {
		return []*schema.Node{{Name: "b", Kind: schema.Flag}, {Name: "a", Kind: schema.Flag}}
	}
	(&schema.Schema{State: true, Root: &schema.Node{Name: "s", Kind: schema.Container, Children: children()}}).Bind()
	defer func() {
		if recover() == nil {
			t.Error("no panic for unsorted children of the configuration")
		}
	}()
	vyos.Configuration(vyos.Pin{}, &schema.Node{Name: vyos.Top, Kind: schema.Container, Children: children()}).Bind()
}

func TestSchemaRoundTrip(t *testing.T) {
	s := sample()
	var a, b bytes.Buffer
	if err := s.Write(&a); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(&b); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("Write is not stable")
	}
	got, err := vyos.Read(&a)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, s) {
		t.Errorf("round trip differs:\n%s", b.String())
	}
	if !bytes.Contains(b.Bytes(), []byte(`"list"`)) || !bytes.Contains(b.Bytes(), []byte(`"uint32"`)) {
		t.Errorf("kinds and bases are not written as names:\n%s", b.String())
	}
}

func TestWriteState(t *testing.T) {
	if err := (&vyos.Config{Schema: schematest.State()}).Write(&bytes.Buffer{}); err == nil {
		t.Error("no error for a module of state")
	}
}

func TestReadErrors(t *testing.T) {
	for _, in := range []string{``, `{`, `{"pin":{},"root":{"name":"vyos","kind":"nonsense"}}`, `{"pin":{},"root":{"name":"vyos","kind":"leaf","type":{"base":"nonsense"}}}`} {
		if _, err := vyos.Read(bytes.NewBufferString(in)); err == nil {
			t.Errorf("Read(%q): no error", in)
		}
	}
}

func TestChild(t *testing.T) {
	root := sample().Root
	if n := root.Child("_6to4"); n == nil || n.NativeName != "6to4" {
		t.Errorf("Child(_6to4) = %v", n)
	}
	if n := vyos.ChildNative(root, "6to4"); n == nil || n.Name != "_6to4" {
		t.Errorf("ChildVyOS(6to4) = %v", n)
	}
	if root.Child("6to4") != nil || vyos.ChildNative(root, "_6to4") != nil || root.Child("nope") != nil {
		t.Error("found a child that does not exist")
	}
}
