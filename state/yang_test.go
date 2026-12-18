package state_test

import (
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/internal/schematest"
	"github.com/uubk/vyos-gnmi/v2/state"
)

// The committed YANG module of every area is what its schema generates,
// and valid.
func TestGeneratedCurrent(t *testing.T) {
	var schemas []*schema.Schema
	for _, a := range state.Areas(state.Options{}) {
		schemas = append(schemas, a.Schema)
	}
	schematest.Generated(t, "../yang", schemas...)
}
