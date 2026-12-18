package schema

import (
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
)

func TestNames(t *testing.T) {
	cases := []struct {
		names []string
		last  int
	}{
		{kindNames, int(schema.Flag)},
		{baseNames, int(schema.Decimal)},
	}
	for _, c := range cases {
		if len(c.names) != c.last+1 {
			t.Errorf("%d names for %d values", len(c.names), c.last+1)
		}
		for i, name := range c.names {
			if name == "" {
				t.Errorf("value %d of %v has no name", i, c.names)
			}
		}
	}
	if kindNames[schema.LeafList] != "leaf-list" || baseNames[schema.Uint64] != "uint64" || baseNames[schema.Decimal] != "decimal64" {
		t.Errorf("names %q, %q, %q", kindNames[schema.LeafList], baseNames[schema.Uint64], baseNames[schema.Decimal])
	}
}
