package schema_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	validate "github.com/uubk/gnxi-kit/v2/schematest"
	"github.com/uubk/vyos-gnmi/v2/internal/schematest"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

func TestYANG(t *testing.T) {
	s := sample()
	var got bytes.Buffer
	if err := s.YANG(&got); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/small.yang")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("YANG differs from testdata/small.yang:\n%s", got.String())
	}
}

func TestYANGVersion(t *testing.T) {
	s := vyos.Configuration(vyos.Pin{Version: "not a version"}, sample().Root)
	if err := s.YANG(&bytes.Buffer{}); err == nil {
		t.Error("no error for a version without a date")
	}
}

func TestYANGRanges(t *testing.T) {
	s := vyos.Configuration(vyos.Pin{Version: "2026.01.02-x"}, &schema.Node{Name: vyos.Top, Kind: schema.Container, Children: []*schema.Node{
		{Name: "n", NativeName: "n", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32, Ranges: []schema.Range{{Min: 20, Max: 30}, {Min: 1, Max: 10}, {Min: 5, Max: 12}}}},
	}})
	var got bytes.Buffer
	if err := s.YANG(&got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got.Bytes(), []byte(`range "1..12 | 20..30";`)) {
		t.Errorf("ranges are not ascending and disjoint:\n%s", got.String())
	}
}

func TestYANGValid(t *testing.T) {
	validate.Validate(t, sample().Schema)
	validate.Validate(t, vyos.Pinned().Schema)
	validate.Validate(t, schematest.State())
}

func TestYANGState(t *testing.T) {
	var got bytes.Buffer
	if err := schematest.State().YANG(&got); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/state.yang")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("YANG differs from testdata/state.yang:\n%s", got.String())
	}
}

func TestYANGRevision(t *testing.T) {
	s := schematest.State()
	s.Revision = "28.11.2026"
	if err := s.YANG(&bytes.Buffer{}); err == nil {
		t.Error("no error for a revision that is no date")
	}
}
