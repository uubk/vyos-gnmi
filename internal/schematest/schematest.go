// Package schematest holds schemas for the tests of schema and data, and
// the check of the committed YANG modules.
package schematest

import "github.com/uubk/gnxi-kit/v2/schema"

// State returns a new module of read-only data, vyos-test-oper.
func State() *schema.Schema {
	return (&schema.Schema{
		Module: "vyos-test-oper", Namespace: "urn:uubk:vyos-test-oper", Prefix: "test-oper",
		Description: "Test state.", Revision: "2026-11-28", State: true,
		Root: &schema.Node{Name: "test-oper", Kind: schema.Container, Children: []*schema.Node{
			{Name: "item", Kind: schema.List, Keys: []string{"name"}, Help: "items", Children: []*schema.Node{{Name: "name", Kind: schema.Leaf},
				{Name: "address", Kind: schema.LeafList, Type: schema.Type{Base: schema.String}},
				{Name: "counters", Kind: schema.Container, Children: []*schema.Node{
					{Name: "rx-bytes", Kind: schema.Leaf, Type: schema.Type{Base: schema.Counter64}},
				}},
				{Name: "mtu", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint32}},
				{Name: "up", Kind: schema.Leaf, Type: schema.Type{Base: schema.Boolean}},
				{Name: "size", Kind: schema.Leaf, Type: schema.Type{Base: schema.Uint64}},
				{Name: "load", Kind: schema.Leaf, Type: schema.Type{Base: schema.Decimal}},
			}},
		}},
	}).Bind()
}
