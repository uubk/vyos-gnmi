package schema

import (
	"bytes"
	"os"
	"reflect"
	"regexp"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
)

func TestPinned(t *testing.T) {
	s := Pinned()
	if want := (Pin{Version: "2026.11.26-0016-rolling", Commit: "f0610eafbe113c65256693bb5e08e171756c49ea"}); s.Pin != want {
		t.Errorf("pin = %+v", s.Pin)
	}
	eth := s.Root.Child("interfaces").Child("ethernet")
	if eth.Kind != schema.List || eth.Keys[0] != "name" {
		t.Errorf("ethernet = kind %v key %q", eth.Kind, eth.Keys[0])
	}
	if n := eth.Child("address"); n.Kind != schema.LeafList {
		t.Errorf("address kind = %v", n.Kind)
	}
	if n := eth.Child("mtu"); n.Type.Base != schema.Uint32 {
		t.Errorf("mtu type = %+v", n.Type)
	}
	if n := s.Root.Child("service").Child("ssh"); n.Kind != schema.Container {
		t.Errorf("ssh kind = %v", n.Kind)
	}
	action := s.Root.Child("system").Child("config-management").Child("commit-confirm").Child("action")
	if !reflect.DeepEqual(action.Type.Enum, []string{"reload", "reboot"}) || action.Defaults[0] != "reboot" {
		t.Errorf("action = %+v", action)
	}
	if s.Root.Child("protocols").Child("eigrp") != nil {
		t.Error("protocols eigrp is in the schema")
	}
	identifier := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	var check func(n *schema.Node, path string)
	check = func(n *schema.Node, path string) {
		path += "/" + n.Name
		if !identifier.MatchString(n.Name) {
			t.Errorf("%s: no YANG identifier", path)
		}
		if n.Kind == schema.List && (len(n.Keys) != 1 || n.Child(n.Keys[0]) == nil) {
			t.Errorf("%s: key %q is missing or also a child", path, n.Keys)
		}
		for _, c := range n.Children {
			check(c, path)
		}
	}
	check(s.Root, "")
}

func TestGeneratedCurrent(t *testing.T) {
	want, err := os.ReadFile("../yang/" + Module + ".yang")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := Pinned().YANG(&got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Error("yang/vyos.yang is not what the schema generates; run make generate")
	}
}
