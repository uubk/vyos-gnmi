package defs

import (
	"fmt"
	"strings"
)

// def is one node of the definitions, merged from all its definitions.
type def struct {
	name    string
	element string
	help    string
	// def is the default value, nil when there is none.
	def       *string
	multi     bool
	valueless bool
	// constrained says that constraints were read; the first definition
	// that has properties decides them.
	constrained bool
	regexes     []string
	validators  []xmlValidator
	groups      bool
	children    []*def
}

func (d *def) child(name string) *def {
	for _, c := range d.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// merge adds the definition x below d. A node defined before keeps its
// children and gains the new ones; the last help and default win.
func (d *def) merge(x *xmlNode, path []string) error {
	element := x.XMLName.Local
	if element != elementNode && element != elementTag && element != elementLeaf {
		return nil
	}
	path = append(path[:len(path):len(path)], x.Name)
	c := d.child(x.Name)
	if c == nil {
		c = &def{name: x.Name, element: element}
		d.children = append(d.children, c)
	} else if c.element != element {
		return fmt.Errorf("%s: defined as %s and as %s", strings.Join(path, " "), c.element, element)
	}
	if x.Default != nil {
		c.def = x.Default
	}
	if p := x.Properties; p != nil {
		if p.Help != nil {
			c.help = strings.Join(strings.Fields(*p.Help), " ")
		}
		c.multi = c.multi || p.Multi != nil
		c.valueless = c.valueless || p.Valueless != nil
		if !c.constrained {
			c.constrained = true
			c.groups = len(p.Groups) > 0
			for _, con := range p.Constraint {
				c.regexes = append(c.regexes, con.Regex...)
				c.validators = append(c.validators, con.Validator...)
			}
		}
	}
	if x.Children != nil {
		for i := range x.Children.Nodes {
			if err := c.merge(&x.Children.Nodes[i], path); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *def) remove(name string) {
	for i, c := range d.children {
		if c.name == name {
			d.children = append(d.children[:i], d.children[i+1:]...)
			return
		}
	}
}

// descend follows the names from d, nil when one is missing.
func (d *def) descend(names ...string) *def {
	for _, name := range names {
		if d = d.child(name); d == nil {
			return nil
		}
	}
	return d
}

// exclude drops the subtrees the build of vyos-1x leaves out of the image.
func exclude(root *def) {
	if d := root.descend("vpn", "ipsec", "remote-access", "radius"); d != nil {
		d.remove("source-address")
	}
	if d := root.descend("protocols"); d != nil {
		d.remove("eigrp")
	}
	if d := root.descend("vrf", "name", "protocols"); d != nil {
		d.remove("eigrp")
	}
}
