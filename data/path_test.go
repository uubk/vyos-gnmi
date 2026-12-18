package data

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	kit "github.com/uubk/gnxi-kit/v2/tree"
)

// parsePath reads /a/b[k=v]/c into elems.
func parsePath(s string) []kit.Elem {
	var elems []kit.Elem
	for _, part := range strings.Split(strings.TrimPrefix(s, "/"), "/") {
		if part == "" {
			continue
		}
		e := kit.Elem{Name: part}
		if i := strings.IndexByte(part, '['); i >= 0 {
			e.Name = part[:i]
			e.Keys = map[string]string{}
			for _, kv := range strings.Split(strings.TrimSuffix(part[i+1:], "]"), "][") {
				k, v, _ := strings.Cut(kv, "=")
				e.Keys[k] = v
			}
		}
		elems = append(elems, e)
	}
	return elems
}

func mustPath(t testing.TB, s string) kit.Path {
	t.Helper()
	p, err := kit.Resolve(pinned, parsePath(s))
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return p
}

func TestResolve(t *testing.T) {
	cases := []struct {
		path  string
		err   error
		whole bool
		canon string
	}{
		{"/vyos", nil, false, "/vyos"},
		{"/vyos:vyos/vyos:interfaces", nil, false, "/vyos/interfaces"},
		{"/vyos/interfaces/ethernet[name=eth0]/mtu", nil, false, "/vyos/interfaces/ethernet[name=eth0]/mtu"},
		{"/vyos/interfaces/ethernet[name=eth0]", nil, false, "/vyos/interfaces/ethernet[name=eth0]"},
		{"/vyos/interfaces/ethernet", nil, true, "/vyos/interfaces/ethernet"},
		{"/vyos/interfaces/ethernet[name=eth0]/name", nil, false, "/vyos/interfaces/ethernet[name=eth0]/name"},
		{"/vyos/interfaces/tunnel[name=tun0]/_6rd-prefix", nil, false, "/vyos/interfaces/tunnel[name=tun0]/_6rd-prefix"},
		{"/vyos/interfaces/ethernet/mtu", kit.ErrBadKeys, false, ""},
		{"/vyos/interfaces/ethernet[foo=x]", kit.ErrBadKeys, false, ""},
		{"/vyos/interfaces/ethernet[name=eth0][foo=x]", kit.ErrBadKeys, false, ""},
		{"/vyos/interfaces/ethernet[name=]", kit.ErrBadKeys, false, ""},
		{"/vyos/interfaces[name=x]", kit.ErrBadKeys, false, ""},
		{"/vyos[name=x]", kit.ErrBadKeys, false, ""},
		{"/vyos/nonsense", kit.ErrNoNode, false, ""},
		{"/other", kit.ErrNoNode, false, ""},
		{"/other:vyos", kit.ErrNoNode, false, ""},
		{"/vyos/other:interfaces", kit.ErrNoNode, false, ""},
		{"/vyos/system/host-name/x", kit.ErrNoNode, false, ""},
		{"/vyos/interfaces/tunnel[name=tun0]/6rd-prefix", kit.ErrNoNode, false, ""},
		{"/", kit.ErrNoNode, false, ""},
	}
	for _, c := range cases {
		p, err := kit.Resolve(pinned, parsePath(c.path))
		if !errors.Is(err, c.err) || (c.err == nil && err != nil) {
			t.Errorf("%s: err = %v, want %v", c.path, err, c.err)
			continue
		}
		if err != nil {
			continue
		}
		if elems := p.Elems(); (p.Schema().Kind == schema.List && len(elems[len(elems)-1].Keys) == 0) != c.whole {
			t.Errorf("%s: list selection", c.path)
		}
		if !reflect.DeepEqual(p.Elems(), parsePath(c.canon)) {
			t.Errorf("%s: Elems = %v", c.path, p.Elems())
		}
	}
	if p := mustPath(t, "/vyos/interfaces/ethernet[name=eth0]/mtu"); p.Schema().Name != "mtu" {
		t.Errorf("Schema = %s", p.Schema().Name)
	}
	if p := mustPath(t, "/vyos"); p.Schema() != pinned {
		t.Error("Schema of the top path is not the root")
	}
}
