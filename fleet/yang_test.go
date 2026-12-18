package fleet_test

import (
	"testing"

	"github.com/uubk/vyos-gnmi/v2/fleet"
	"github.com/uubk/vyos-gnmi/v2/internal/schematest"
)

// The committed YANG modules are what the schemas generate, and valid.
func TestGeneratedCurrent(t *testing.T) {
	schematest.Generated(t, "../yang", fleet.Config, fleet.State)
}
