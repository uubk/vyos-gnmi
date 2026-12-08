package schema

import (
	"bytes"
	_ "embed"
	"sync"
)

//go:embed vyos.json
var pinnedJSON []byte

var pinned = sync.OnceValue(func() *Config {
	s, err := Read(bytes.NewReader(pinnedJSON))
	if err != nil {
		panic("schema/vyos.json: " + err.Error())
	}
	return s.Bind()
})

// Pinned returns the schema of the pinned VyOS build. The schema is
// shared: it must not be modified.
func Pinned() *Config { return pinned() }
