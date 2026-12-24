package defs

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

const (
	keyName = "name"
	// keyFallback names the key of a list whose entries have a child keyName.
	keyFallback = "tag"
)

var (
	identifier      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	identifierChars = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// choice is a regex that lists literal values; a dot would match any
	// character, so it is no literal.
	choice      = regexp.MustCompile(`^\(([A-Za-z0-9_-]+(\|[A-Za-z0-9_-]+)*)\)$`)
	numberRange = regexp.MustCompile(`^([0-9]+)-([0-9]+)$`)
)

var validatorBases = map[string]schema.Base{
	"ipv4-address": schema.IPv4Address,
	"ipv6-address": schema.IPv6Address,
	"ip-address":   schema.IPAddress,
	"ipv4-prefix":  schema.IPv4Prefix,
	"ipv6-prefix":  schema.IPv6Prefix,
	"ip-prefix":    schema.IPPrefix,
	"mac-address":  schema.MACAddress,
}

const validatorNumeric = "numeric"

// The definitions mark no secrets, so leaves are secret by name: those of
// vyos-1x's python/vyos/utils/strip_config.py at VYOS_1X_COMMIT and the
// others of the same kind, such as WireGuard's preshared-key, which it
// misses. Certificates and public keys are not secret.
var (
	secretNames = map[string]bool{
		"password": true, "plaintext-password": true, "encrypted-password": true, "passphrase": true,
		"private-key": true, "preshared-key": true, "shared-secret": true, "shared-secret-key": true, "pre-shared-secret": true,
		"secret": true, "client-secret": true, "token": true, "ipv6-peer-interface-id-secret": true,
	}
	// secretKeyParents are the parents whose leaf "key" is secret; elsewhere
	// it is a GRE key, a public key or the name of one.
	secretKeyParents = map[string]bool{
		"private": true, "shared-secret": true, "static": true, "peer": true, "wep": true,
		"server": true, "dynamic-author": true, "otp": true, "id": true, "secondary": true,
	}
)

func isSecret(path []string) bool {
	name := path[len(path)-1]
	return secretNames[name] || name == "key" && len(path) > 1 && secretKeyParents[path[len(path)-2]]
}

func convert(root *def) (*schema.Node, error) {
	top := &schema.Node{Name: vyos.Top, Kind: schema.Container}
	children, err := convertChildren(root, nil)
	if err != nil {
		return nil, err
	}
	top.Children = children
	return top, nil
}

func convertChildren(d *def, path []string) ([]*schema.Node, error) {
	var out []*schema.Node
	names := map[string]string{}
	for _, c := range d.children {
		childPath := append(path[:len(path):len(path)], c.name)
		where := strings.Join(childPath, " ")
		if !identifierChars.MatchString(c.name) {
			return nil, fmt.Errorf("%s: name is no YANG identifier", where)
		}
		n := &schema.Node{Name: c.name, NativeName: c.name, Help: c.help}
		if !identifier.MatchString(n.Name) {
			n.Name = "_" + n.Name
		}
		if other, ok := names[n.Name]; ok {
			return nil, fmt.Errorf("%s: YANG name %s is also the name of %s", where, n.Name, other)
		}
		names[n.Name] = c.name
		switch c.element {
		case elementNode, elementTag:
			children, err := convertChildren(c, childPath)
			if err != nil {
				return nil, err
			}
			n.Children = children
			if c.element == elementTag {
				n.Kind = schema.List
				key, err := keyOf(n)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", where, err)
				}
				vyos.SetKey(n, key)
			}
		case elementLeaf:
			n.Secret = !c.valueless && isSecret(childPath)
			switch {
			case c.valueless:
				n.Kind = schema.Flag
			case c.multi:
				n.Kind = schema.LeafList
				n.Type = typeOf(c)
			default:
				n.Kind = schema.Leaf
				n.Type = typeOf(c)
				if c.def != nil {
					if *c.def != "" {
						n.Defaults = []string{*c.def}
					}
					if _, err := n.Type.Canonical(*c.def); err != nil {
						n.Type = schema.Type{}
					}
				}
			}
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func keyOf(list *schema.Node) (string, error) {
	if list.Child(keyName) == nil {
		return keyName, nil
	}
	if list.Child(keyFallback) == nil {
		return keyFallback, nil
	}
	return "", fmt.Errorf("entries have children %s and %s, no name is left for the key", keyName, keyFallback)
}

// typeOf is the type the constraints of a leaf allow without being narrower
// than them; a string when they are not understood.
func typeOf(d *def) schema.Type {
	if d.groups {
		return schema.Type{}
	}
	count := len(d.regexes) + len(d.validators)
	if count == 0 {
		return schema.Type{}
	}
	if len(d.regexes) == 0 {
		if ranges, ok := numericRanges(d.validators); ok {
			return schema.Type{Base: schema.Uint32, Ranges: ranges}
		}
	}
	if count != 1 {
		return schema.Type{}
	}
	if len(d.regexes) == 1 {
		if m := choice.FindStringSubmatch(d.regexes[0]); m != nil {
			return schema.Type{Base: schema.Enum, Enum: strings.Split(m[1], "|")}
		}
		return schema.Type{}
	}
	v := d.validators[0]
	if base, ok := validatorBases[v.Name]; ok && v.Argument == "" {
		return schema.Type{Base: base}
	}
	return schema.Type{}
}

// numericRanges returns the ranges of validators that are all "numeric"
// with nothing but --range arguments within uint32.
func numericRanges(validators []xmlValidator) ([]schema.Range, bool) {
	var ranges []schema.Range
	for _, v := range validators {
		if v.Name != validatorNumeric {
			return nil, false
		}
		args := strings.Fields(v.Argument)
		if len(args) == 0 || len(args)%2 != 0 {
			return nil, false
		}
		for i := 0; i < len(args); i += 2 {
			m := numberRange.FindStringSubmatch(args[i+1])
			if args[i] != "--range" || m == nil {
				return nil, false
			}
			lo, errLo := strconv.ParseUint(m[1], 10, 32)
			hi, errHi := strconv.ParseUint(m[2], 10, 32)
			if errLo != nil || errHi != nil || lo > hi {
				return nil, false
			}
			ranges = append(ranges, schema.Range{Min: int64(lo), Max: int64(hi)})
		}
	}
	return ranges, true
}
