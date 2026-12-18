// Package data translates between VyOS configurations and schema-bound trees.
package data

import (
	"slices"

	"github.com/uubk/gnxi-kit/v2/schema"
	"github.com/uubk/gnxi-kit/v2/tree"
)

// Command is one command for the router.
type Command struct {
	// Delete says to delete the path; otherwise it is set.
	Delete bool
	// Path in VyOS names; for a set, the value is its last element.
	Path []string
}

// Commands returns what makes a router that holds old hold new: the
// deletes, then the sets. Only paths the schema knows are touched.
func Commands(old, new *tree.Node) []Command {
	var d differ
	d.children(old, new, nil)
	return append(d.deletes, d.sets...)
}

type differ struct {
	deletes, sets []Command
}

func (d *differ) delete(path []string) {
	d.deletes = append(d.deletes, Command{Delete: true, Path: path})
}

func (d *differ) set(path []string) {
	d.sets = append(d.sets, Command{Path: path})
}

func extend(path []string, names ...string) []string {
	return append(path[:len(path):len(path)], names...)
}

// children compares two containers or entries of the same schema node.
func (d *differ) children(old, new *tree.Node, path []string) {
	for _, s := range new.Schema().Children {
		o, n := old.Child(s), new.Child(s)
		childPath := extend(path, s.NativeName)
		switch {
		case o == nil && n == nil:
		case n == nil:
			d.delete(childPath)
		case o == nil:
			// The router may hold values of the list that do not fit the
			// schema and so are not in the tree; a set would add to them.
			if s.Kind == schema.LeafList {
				d.delete(childPath)
			}
			d.added(n, childPath)
		default:
			d.changed(o, n, childPath)
		}
	}
}

func (d *differ) changed(o, n *tree.Node, path []string) {
	switch n.Schema().Kind {
	case schema.Container:
		d.children(o, n, path)
	case schema.List:
		was, is := entries(o), entries(n)
		for _, e := range o.Children() {
			if key := entryKey(e); is[key] == nil {
				d.delete(extend(path, key))
			}
		}
		for _, e := range n.Children() {
			key := entryKey(e)
			entryPath := extend(path, key)
			if oe := was[key]; oe != nil {
				d.children(oe, e, entryPath)
			} else {
				d.added(e, entryPath)
			}
		}
	case schema.Leaf:
		if o.Values()[0] != n.Values()[0] {
			d.set(extend(path, n.Values()[0]))
		}
	case schema.LeafList:
		// The router appends a value that is set, so a changed list is
		// built again from nothing.
		if !slices.Equal(o.Values(), n.Values()) {
			d.delete(path)
			d.added(n, path)
		}
	}
}

// added sets everything of n, whose path is new on the router.
func (d *differ) added(n *tree.Node, path []string) {
	switch {
	case n.IsList():
		for _, e := range n.Children() {
			d.added(e, extend(path, entryKey(e)))
		}
	case n.Schema().Kind == schema.Container || n.IsEntry():
		if len(n.Children()) == 0 {
			d.set(path)
			return
		}
		for _, c := range n.Children() {
			d.added(c, extend(path, c.Schema().NativeName))
		}
	case n.Schema().Kind == schema.Flag:
		d.set(path)
	default:
		for _, v := range n.Values() {
			d.set(extend(path, v))
		}
	}
}

func entries(n *tree.Node) map[string]*tree.Node {
	byKey := make(map[string]*tree.Node)
	for _, e := range n.Children() {
		byKey[entryKey(e)] = e
	}
	return byKey
}

func entryKey(e *tree.Node) string { return e.Keys()[e.Schema().Keys[0]] }
