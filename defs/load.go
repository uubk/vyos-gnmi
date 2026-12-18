// Package defs reads the XML interface definitions of vyos-1x into a schema.
package defs

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
)

// Load reads the interface-definitions directory dir of vyos-1x and returns
// the top container of its schema.
func Load(dir string) (*schema.Node, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.xml.in"))
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no interface definitions in %s", dir)
	}
	sort.Strings(files)
	root := &def{element: elementNode}
	for _, file := range files {
		text, err := transclude(dir, file, nil)
		if err != nil {
			return nil, err
		}
		var doc xmlDefinition
		if err := xml.Unmarshal(text, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", file, err)
		}
		for i := range doc.Nodes {
			if err := root.merge(&doc.Nodes[i], nil); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
		}
	}
	exclude(root)
	return convert(root)
}

var includeLine = regexp.MustCompile(`^ *#include <(.+)>$`)

// transclude returns the text of file with every "#include <glob>" line
// replaced by the files the glob matches below dir, in name order; within
// holds the files that include file.
func transclude(dir, file string, within []string) ([]byte, error) {
	if slices.Contains(within, file) {
		return nil, fmt.Errorf("%s: includes itself through %s", file, strings.Join(within, ", "))
	}
	within = append(within[:len(within):len(within)], file)
	text, err := os.ReadFile(file) //nolint:gosec // the definitions the generator is given to read
	if err != nil {
		return nil, fmt.Errorf("read definition: %w", err)
	}
	var out bytes.Buffer
	for _, line := range bytes.SplitAfter(text, []byte("\n")) {
		m := includeLine.FindSubmatch(bytes.TrimRight(line, "\r\n"))
		if m == nil {
			out.Write(line)
			continue
		}
		pattern := filepath.Join(dir, string(m[1]))
		included, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("%s: include %s: %w", file, m[1], err)
		}
		if len(included) == 0 {
			return nil, fmt.Errorf("%s: include %s matches no file", file, m[1])
		}
		sort.Strings(included)
		for _, inc := range included {
			part, err := transclude(dir, inc, within)
			if err != nil {
				return nil, err
			}
			out.Write(part)
		}
	}
	return out.Bytes(), nil
}

const (
	elementNode = "node"
	elementTag  = "tagNode"
	elementLeaf = "leafNode"
)

type xmlDefinition struct {
	Nodes []xmlNode `xml:",any"`
}

type xmlNode struct {
	XMLName    xml.Name
	Name       string         `xml:"name,attr"`
	Properties *xmlProperties `xml:"properties"`
	Default    *string        `xml:"defaultValue"`
	Children   *xmlDefinition `xml:"children"`
}

type xmlProperties struct {
	Help       *string         `xml:"help"`
	Constraint []xmlConstraint `xml:"constraint"`
	Groups     []struct{}      `xml:"constraintGroup"`
	Multi      *struct{}       `xml:"multi"`
	Valueless  *struct{}       `xml:"valueless"`
}

type xmlConstraint struct {
	Regex     []string       `xml:"regex"`
	Validator []xmlValidator `xml:"validator"`
}

type xmlValidator struct {
	Name     string `xml:"name,attr"`
	Argument string `xml:"argument,attr"`
}
