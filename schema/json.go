package schema

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/uubk/gnxi-kit/v2/schema"
)

var kindNames = []string{schema.Container: "container", schema.List: "list", schema.Leaf: "leaf", schema.LeafList: "leaf-list", schema.Flag: "flag"}

var baseNames = []string{
	schema.String: "string", schema.Uint32: "uint32", schema.Enum: "enum",
	schema.IPv4Address: "ipv4-address", schema.IPv6Address: "ipv6-address", schema.IPAddress: "ip-address",
	schema.IPv4Prefix: "ipv4-prefix", schema.IPv6Prefix: "ipv6-prefix", schema.IPPrefix: "ip-prefix",
	schema.MACAddress: "mac-address", schema.Counter64: "counter64", schema.Boolean: "boolean",
	schema.Uint64: "uint64", schema.Decimal: "decimal64",
}

type jsonSchema struct {
	Pin  jsonPin   `json:"pin"`
	Root *jsonNode `json:"root"`
}

type jsonPin struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

type jsonNode struct {
	Name     string      `json:"name"`
	VyOS     string      `json:"vyos,omitempty"`
	Kind     string      `json:"kind"`
	Key      string      `json:"key,omitempty"`
	Type     *jsonType   `json:"type,omitempty"`
	Help     string      `json:"help,omitempty"`
	Default  string      `json:"default,omitempty"`
	Secret   bool        `json:"secret,omitempty"`
	Children []*jsonNode `json:"children,omitempty"`
}

type jsonType struct {
	Base   string     `json:"base"`
	Ranges [][2]int64 `json:"ranges,omitempty"`
	Enum   []string   `json:"enum,omitempty"`
}

// Write writes the schema of the configuration as JSON; the same schema
// gives the same bytes. A module of state has no JSON form.
func (s *Config) Write(w io.Writer) error {
	if s.State {
		return fmt.Errorf("write schema: %s is a module of state", s.Module)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", " ")
	enc.SetEscapeHTML(false)
	return enc.Encode(jsonSchema{Pin: jsonPin(s.Pin), Root: toJSON(s.Root)})
}

func toJSON(n *schema.Node) *jsonNode {
	j := &jsonNode{Name: n.Name, VyOS: n.NativeName, Kind: kindNames[n.Kind], Help: n.Help, Secret: n.Secret}
	if len(n.Keys) > 0 {
		j.Key = n.Keys[0]
	}
	if len(n.Defaults) > 0 {
		j.Default = n.Defaults[0]
	}
	if n.Kind == schema.Leaf || n.Kind == schema.LeafList {
		j.Type = &jsonType{Base: baseNames[n.Type.Base], Enum: n.Type.Enum}
		for _, r := range n.Type.Ranges {
			j.Type.Ranges = append(j.Type.Ranges, [2]int64{r.Min, r.Max})
		}
	}
	for _, c := range n.Children[len(n.Keys):] {
		j.Children = append(j.Children, toJSON(c))
	}
	return j
}

// Read reads a schema that Write wrote. Its nodes are not bound.
func Read(r io.Reader) (*Config, error) {
	var j jsonSchema
	if err := json.NewDecoder(r).Decode(&j); err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	if j.Root == nil {
		return nil, fmt.Errorf("read schema: no root")
	}
	root, err := fromJSON(j.Root)
	if err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	return Configuration(Pin(j.Pin), root), nil
}

func fromJSON(j *jsonNode) (*schema.Node, error) {
	n := &schema.Node{Name: j.Name, NativeName: j.VyOS, Help: j.Help, Secret: j.Secret}
	if j.Key != "" {
		SetKey(n, j.Key)
	}
	if j.Default != "" {
		n.Defaults = []string{j.Default}
	}
	kind, ok := index(kindNames, j.Kind)
	if !ok {
		return nil, fmt.Errorf("node %s: unknown kind %q", j.Name, j.Kind)
	}
	n.Kind = schema.Kind(kind)
	if j.Type != nil {
		base, ok := index(baseNames, j.Type.Base)
		if !ok {
			return nil, fmt.Errorf("node %s: unknown type %q", j.Name, j.Type.Base)
		}
		n.Type = schema.Type{Base: schema.Base(base), Enum: j.Type.Enum}
		for _, r := range j.Type.Ranges {
			n.Type.Ranges = append(n.Type.Ranges, schema.Range{Min: r[0], Max: r[1]})
		}
	}
	for _, c := range j.Children {
		child, err := fromJSON(c)
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, child)
	}
	return n, nil
}

func index(names []string, name string) (int, bool) {
	for i, n := range names {
		if n == name {
			return i, true
		}
	}
	return 0, false
}
