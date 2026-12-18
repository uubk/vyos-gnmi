package schematest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	validate "github.com/uubk/gnxi-kit/v2/schematest"
)

// Generated checks that the YANG module of each schema committed in dir is
// what the schema generates, and that yanglint, when installed, takes it.
func Generated(t *testing.T, dir string, schemas ...*schema.Schema) {
	t.Helper()
	for _, s := range schemas {
		file := filepath.Join(dir, s.Module+".yang")
		want, err := os.ReadFile(file) //nolint:gosec // a module of the repository
		if err != nil {
			t.Errorf("%v; run make generate", err)
			continue
		}
		var got bytes.Buffer
		if err := s.YANG(&got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want) {
			t.Errorf("%s is not what the schema generates; run make generate", file)
		}
		t.Run(s.Module, func(t *testing.T) { validate.Validate(t, s) })
	}
}
