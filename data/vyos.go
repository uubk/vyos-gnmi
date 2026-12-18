package data

import (
	"errors"
	"fmt"

	"github.com/uubk/gnxi-kit/v2/orderedjson"
	"github.com/uubk/gnxi-kit/v2/tree"

	"github.com/uubk/gnxi-kit/v2/schema"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

// FromVyOS builds the tree of a configuration as the router's API gives it
// in JSON. unknown lists the VyOS paths that the schema does not know, or
// whose value does not fit it; they are left out of the tree.
func FromVyOS(root *schema.Node, raw []byte) (result *tree.Node, unknown [][]string, err error) {
	v, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("configuration of the router: %w", err)
	}
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, nil, errors.New("configuration of the router: not a JSON object")
	}
	r := &reader{}
	result, err = tree.BuildObject(root, r.children(root, o, nil))
	return result, r.unknown, err
}

type reader struct {
	unknown [][]string
}

func (r *reader) skip(path []string) {
	r.unknown = append(r.unknown, append([]string(nil), path...))
}

// children reads the members of o as children of the schema node s.
func (r *reader) children(s *schema.Node, o *orderedjson.Object, path []string) *orderedjson.Object {
	out := orderedjson.Object{}
	for _, member := range *o {
		name := member.Name
		childPath := append(path[:len(path):len(path)], name)
		cs := vyos.ChildNative(s, name)
		if cs == nil {
			r.skip(childPath)
			continue
		}
		if n := r.node(cs, member.Value, childPath); n != nil {
			out = append(out, orderedjson.Member{Name: cs.Name, Value: n})
		}
	}
	return &out
}

// node reads v as the node s, nil when its shape or value does not fit.
func (r *reader) node(s *schema.Node, v any, path []string) any {
	switch s.Kind {
	case schema.Container:
		if o, ok := v.(*orderedjson.Object); ok {
			return r.children(s, o, path)
		}
	case schema.List:
		o, ok := v.(*orderedjson.Object)
		if !ok {
			break
		}
		var list []any
		for _, member := range *o {
			key := member.Name
			entryPath := append(path[:len(path):len(path)], key)
			eo, ok := member.Value.(*orderedjson.Object)
			if !ok || key == "" {
				r.skip(entryPath)
				continue
			}
			entry := r.children(s, eo, entryPath)
			*entry = append(*entry, orderedjson.Member{Name: s.Keys[0], Value: key})
			list = append(list, entry)
		}
		if len(list) == 0 {
			return nil
		}
		return list
	case schema.Flag:
		if o, ok := v.(*orderedjson.Object); ok && len(*o) == 0 {
			return []any{nil}
		}
	case schema.Leaf:
		if text, ok := v.(string); ok {
			if c, err := s.Type.Canonical(text); err == nil {
				return scalar(s, c)
			}
		}
	case schema.LeafList:
		// A leaf-list with one value arrives as a plain string.
		items, ok := v.([]any)
		if text, single := v.(string); single {
			items, ok = []any{text}, true
		}
		if !ok || len(items) == 0 {
			break
		}
		var n []any
		for _, item := range items {
			text, ok := item.(string)
			if !ok {
				r.skip(path)
				return nil
			}
			c, err := s.Type.Canonical(text)
			if err != nil {
				r.skip(path)
				return nil
			}
			n = append(n, scalar(s, c))
		}
		return n
	}
	r.skip(path)
	return nil
}

func scalar(s *schema.Node, canonical string) any {
	if s.Type.Base == schema.Boolean {
		return canonical == "true"
	}
	return canonical
}
