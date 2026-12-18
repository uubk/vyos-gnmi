package vyosconf

import (
	"bytes"
	"strings"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/fleet"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/state"
)

func TestYANG(t *testing.T) {
	type yangCase struct {
		args []string
		want string // start of the output, or part of the error
		ok   bool
	}
	cases := []yangCase{
		{[]string{"yang"}, "module vyos {", true},
		{[]string{"yang", "-module", "vyos"}, "module vyos {", true},
		{[]string{"yang", "extra"}, "usage", false},
	}
	known := []string{vyos.Module, fleet.Config.Module, fleet.State.Module}
	for _, a := range state.Areas(state.Options{}) {
		m := a.Schema.Module
		cases = append(cases, yangCase{[]string{"yang", "-module", m}, "module " + m + " {", true})
		known = append(known, m)
	}
	for _, m := range []string{fleet.Config.Module, fleet.State.Module} {
		cases = append(cases, yangCase{[]string{"yang", "-module", m}, "module " + m + " {", true})
	}
	cases = append(cases, yangCase{[]string{"yang", "-module", "nope"}, strings.Join(known, ", "), false})
	for _, c := range cases {
		var out bytes.Buffer
		err := Main(c.args, &out, &bytes.Buffer{})
		switch {
		case c.ok && (err != nil || !strings.HasPrefix(out.String(), c.want)):
			t.Errorf("%v: %v, output starts %.40q", c.args, err, out.String())
		case !c.ok && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%v: err = %v, want it to hold %q", c.args, err, c.want)
		}
	}
}
