// Package schema loads the pinned VyOS configuration model.
package schema

import (
	"fmt"
	"regexp"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// The YANG module of the configuration.
const (
	Module    = "vyos"
	namespace = "urn:uubk:vyos"
	// Top is the name of the top container.
	Top = "vyos"
)

// SetKey adds the string key leaf before the native children of a tag node.
func SetKey(n *schema.Node, key string) {
	n.Keys = []string{key}
	n.Children = append([]*schema.Node{{Name: key, Kind: schema.Leaf}}, n.Children...)
}

// ChildNative returns the child the router names, excluding synthetic keys.
func ChildNative(n *schema.Node, name string) *schema.Node {
	for _, c := range n.Children[len(n.Keys):] {
		if c.NativeName == name {
			return c
		}
	}
	return nil
}

// Pin is the VyOS build a schema describes.
type Pin struct {
	// Version is the version of the image, as the router reports it.
	Version string
	// Commit is the commit of vyos-1x the definitions are read at.
	Commit string
}

// Config is the configuration module and the VyOS build it describes.
type Config struct {
	*schema.Schema
	Pin Pin
}

var versionDate = regexp.MustCompile(`^([0-9]{4})\.([0-9]{2})\.([0-9]{2})`)

// Configuration returns the schema of the configuration of the build pin
// names. Its revision is the date the version starts with, "" without one.
func Configuration(pin Pin, root *schema.Node) *Config {
	s := &Config{Pin: pin, Schema: &schema.Schema{
		Module: Module, Namespace: namespace, Prefix: Module,
		Description:           "Configuration of VyOS " + pin.Version + ", shaped like its configuration tree.",
		Root:                  root,
		RevisionDescription:   "VyOS " + pin.Version + ", vyos-1x " + pin.Commit + ".",
		NativeNameExtension:   "vyos-name",
		NativeNameDescription: "The name of the node in the VyOS configuration, where it is no YANG identifier.",
	}}
	if m := versionDate.FindStringSubmatch(pin.Version); m != nil {
		s.Revision = m[1] + "-" + m[2] + "-" + m[3]
	}
	return s
}

// Bind sets Module on every node of the tree to s.Module and returns s.
// It panics when children of the configuration are not sorted by Name.
func (s *Config) Bind() *Config {
	checkOrder(s.Root, "")
	s.Schema.Bind()
	return s
}

func checkOrder(n *schema.Node, path string) {
	path += "/" + n.Name
	for i, c := range n.Children {
		if i > len(n.Keys) && n.Children[i-1].Name >= c.Name {
			panic(fmt.Sprintf("schema: children of %s are not sorted by name: %s before %s", path, n.Children[i-1].Name, c.Name))
		}
		checkOrder(c, path)
	}
}
