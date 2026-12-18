// Package vyosconf is the vyosconf command: it generates the schema from
// the VyOS definitions, and the YANG modules from the schema and from the
// state areas.
package vyosconf

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/defs"
	"github.com/uubk/vyos-gnmi/v2/fleet"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/state"
)

const usage = `usage:
  vyosconf schema -definitions DIR -version VERSION -commit COMMIT
      write the schema of the interface definitions in DIR
  vyosconf yang [-module NAME]
      write a YANG module: that of the pinned schema, or the state or
      gateway module named`

// Main runs the command with args, the arguments after its name.
func Main(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "schema":
		return writeSchema(args[1:], stdout, stderr)
	case "yang":
		return writeYANG(args[1:], stdout, stderr)
	}
	return errors.New(usage)
}

func writeYANG(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vyosconf yang", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("module", vyos.Module, "module to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(usage)
	}
	modules := []*schema.Schema{vyos.Pinned().Schema, fleet.Config, fleet.State}
	for _, a := range state.Areas(state.Options{}) {
		modules = append(modules, a.Schema)
	}
	var known []string
	for _, m := range modules {
		if m.Module == *name {
			return m.YANG(stdout)
		}
		known = append(known, m.Module)
	}
	return fmt.Errorf("no module %s; the modules are %s", *name, strings.Join(known, ", "))
}

func writeSchema(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("vyosconf schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("definitions", "", "interface-definitions directory of vyos-1x")
	version := fs.String("version", "", "version of the VyOS image the definitions belong to")
	commit := fs.String("commit", "", "commit of vyos-1x the definitions are read at")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *version == "" || *commit == "" || fs.NArg() > 0 {
		return errors.New(usage)
	}
	root, err := defs.Load(*dir)
	if err != nil {
		return fmt.Errorf("load definitions: %w", err)
	}
	return vyos.Configuration(vyos.Pin{Version: *version, Commit: *commit}, root).Write(stdout)
}
