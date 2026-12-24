// Package fleet is the model of the routers a gateway serves, each a
// target: the module vyos-gnmi-gateway holds what the gateway is told of each,
// vyos-gnmi-gateway-oper how it stands with each. A gateway serves both as the
// target "", its own.
package fleet

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

const (
	revision  = "2026-12-07"
	namespace = "urn:uubk:"
	// Redacted is what the API key of every target reads as.
	Redacted = "redacted"
	listName = "target"
	keyName  = "name"
	// defaultsName names the container of the members a target takes where
	// it states none of its own.
	defaultsName = "defaults"
)

// APIKeyPrefix starts the name of the API key of a target in the secrets.
const APIKeyPrefix = "api-key."

// minStatePoll is the shortest base interval of state polls.
const minStatePoll = time.Second

// The members as the gateway takes them where neither the defaults nor a
// target states them. A change that holds is saved.
const (
	defaultReread    = 5 * time.Minute
	defaultGuard     = 2 * time.Minute
	defaultStatePoll = 10 * time.Second
	defaultStateMax  = 10000
	defaultAPIKeyID  = "gnmi"
)

func leaf(name string, base schema.Base, help string) *schema.Node {
	return &schema.Node{Name: name, Kind: schema.Leaf, Type: schema.Type{Base: base}, Help: help}
}

func module(name, top, description string, state bool, children ...*schema.Node) *schema.Schema {
	return (&schema.Schema{
		Module: name, Namespace: namespace + name, Prefix: top, Description: description, Revision: revision, State: state,
		Root: &schema.Node{Name: top, Kind: schema.Container, Children: children},
	}).Bind()
}

// unless is "d unless stated" in the help of a member of a duration, d as
// short as it goes: 5m, not 5m0s.
func unless(d time.Duration) string {
	text := d.String()
	if d%time.Minute == 0 {
		text = strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return text + " unless stated"
}

// shared are the leaves the defaults and a target share: a target takes
// one of them from the defaults where it states none of its own.
func shared() []*schema.Node {
	return []*schema.Node{
		leaf("tls-insecure", schema.Boolean, "Whether the router's certificate goes unchecked; false unless stated; cannot be true with a CA or pin"),
		leaf("ca", schema.String, "PEM certificates to trust instead of the host's CAs for HTTPS; the hostname is still checked; empty clears an inherited CA"),
		leaf("cert-sha256", schema.String, "Hex SHA-256 of the exact DER leaf certificate for HTTPS, instead of CA and hostname checks; empty clears an inherited pin"),
		leaf("reread", schema.String, "How often to read the configuration of the router again, a duration; "+unless(defaultReread)),
		leaf("save", schema.Boolean, "Save the configuration on the router after a change that holds; true unless stated"),
		leaf("guard", schema.String, "Commit-confirm window, a duration of whole minutes: the router reverts a change by itself unless the gateway can still read it afterwards; 0 turns this off; "+unless(defaultGuard)),
		leaf("allow-reboot", schema.Boolean, "Change a router that reverts an unconfirmed commit by reboot (its default) instead of by reload; false unless stated"),
		leaf("state-poll", schema.String, "How often to read the state of the interfaces, BGP and IPsec from the router's GraphQL API, a duration; the system is read every second time, neighbours, routes, the BGP table, DHCP and WireGuard every third, LLDP every sixth; 0 serves no state; "+unless(defaultStatePoll)),
		leaf("state-max-routes", schema.Uint32, "The most routes of one address family whose table is read; above it only the counts are served; 0 reads no table; "+strconv.Itoa(defaultStateMax)+" unless stated"),
		leaf("state-max-bgp-prefixes", schema.Uint32, "The most prefixes of one address family whose BGP table is read; above it only their number is served; 0 reads no table; "+strconv.Itoa(defaultStateMax)+" unless stated"),
		leaf("api-key-id", schema.String, "The entry of \"service https api keys id\" that holds the gateway's API key: a change of its key changes the gateway's along with the router's; \""+defaultAPIKeyID+"\" unless stated"),
	}
}

// Config is the schema of what the gateway is told of its targets: each one,
// and what they share.
var Config = module("vyos-gnmi-gateway", "gateway", "The routers a gNMI gateway serves, each a target, and what they share.", false,
	&schema.Node{Name: defaultsName, Kind: schema.Container, Help: "The members of every target that states none of its own", Children: shared()},
	list(append([]*schema.Node{
		leaf("address", schema.String, "URL of the router's API, without a user or password"),
		leaf("api-key", schema.String, "The API key of the router, which reads as \""+Redacted+"\"; the secrets hold it as "+APIKeyPrefix+"<name>, never the targets file"),
	}, shared()...)...),
)

// list is the list of the targets, with children after the name that keys it.
func list(children ...*schema.Node) *schema.Node {
	return &schema.Node{Name: listName, Kind: schema.List, Keys: []string{keyName}, Help: "The routers the gateway serves, by the name a request names its target by",
		Children: append([]*schema.Node{leaf(keyName, schema.String, "")}, children...)}
}

// Members are what the defaults state for every target, or a target for
// itself: nil for a member not stated. An API key is a target's alone.
type Members struct {
	TLSInsecure         *bool   `json:"tls-insecure,omitempty"`
	CA                  *string `json:"ca,omitempty"`
	CertSHA256          *string `json:"cert-sha256,omitempty"`
	Reread              *string `json:"reread,omitempty"`
	Save                *bool   `json:"save,omitempty"`
	Guard               *string `json:"guard,omitempty"`
	AllowReboot         *bool   `json:"allow-reboot,omitempty"`
	StatePoll           *string `json:"state-poll,omitempty"`
	StateMaxRoutes      *uint32 `json:"state-max-routes,omitempty"`
	StateMaxBGPPrefixes *uint32 `json:"state-max-bgp-prefixes,omitempty"`
	APIKeyID            *string `json:"api-key-id,omitempty"`
}

// Entry is a target as the targets file states it: its name, address and
// API key, which no default gives, and the members it states of itself.
type Entry struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	APIKey  *string `json:"api-key,omitempty"`
	Members
}

// Doc is the targets file: the members the defaults state, and each target
// with those it states of itself.
type Doc struct {
	Defaults *Members `json:"defaults,omitempty"`
	Targets  []Entry  `json:"target,omitempty"`
}

// Keys are the API keys the secrets hold, by the name of the target each is
// the key of.
type Keys map[string]string

// Target is a router as the gateway serves it: what the defaults and its
// entry state, and its API key.
type Target struct {
	Name    string
	Address string
	APIKey  string
	// TLSInsecure leaves the router's certificate unchecked.
	TLSInsecure bool
	// CA is the PEM trust bundle, empty to use the host's CAs unless pinned.
	CA string
	// CertSHA256 is the lowercase hex pin of the exact leaf certificate.
	CertSHA256 string
	// Reread is how often the router is read again.
	Reread time.Duration
	// Save saves the configuration after a change that holds.
	Save bool
	// Guard is the commit-confirm window in minutes; 0 turns the guard off.
	Guard int
	// AllowReboot lets a change go to a router that reverts by reboot.
	AllowReboot bool
	// StatePoll is the base interval of state polls, 0 for no state.
	StatePoll time.Duration
	// StateMaxRoutes is the most routes of one address family whose table is
	// read.
	StateMaxRoutes int
	// StateMaxBGPPrefixes is the most prefixes of one address family whose BGP
	// table is read.
	StateMaxBGPPrefixes int
	// APIKeyID is the entry of the router's API keys that holds APIKey.
	APIKeyID string
}

// or is own where it is stated, else what the defaults state.
func or[T any](own, shared *T) *T {
	if own != nil {
		return own
	}
	return shared
}

// over returns the members in force as stated: each of m, else the one def
// states; def may be nil.
func (m Members) over(def *Members) Members {
	if def == nil {
		return m
	}
	return Members{
		TLSInsecure:         or(m.TLSInsecure, def.TLSInsecure),
		CA:                  or(m.CA, def.CA),
		CertSHA256:          or(m.CertSHA256, def.CertSHA256),
		Reread:              or(m.Reread, def.Reread),
		Save:                or(m.Save, def.Save),
		Guard:               or(m.Guard, def.Guard),
		AllowReboot:         or(m.AllowReboot, def.AllowReboot),
		StatePoll:           or(m.StatePoll, def.StatePoll),
		StateMaxRoutes:      or(m.StateMaxRoutes, def.StateMaxRoutes),
		StateMaxBGPPrefixes: or(m.StateMaxBGPPrefixes, def.StateMaxBGPPrefixes),
		APIKeyID:            or(m.APIKeyID, def.APIKeyID),
	}
}

// check sets on t the members m states and refuses those that do not fit; a
// member not stated leaves t as it is.
func (m Members) check(t *Target) error {
	var err error
	if m.Reread != nil {
		if t.Reread, err = time.ParseDuration(*m.Reread); err != nil || t.Reread <= 0 {
			return fmt.Errorf("reread takes a duration above 0, not %q", *m.Reread)
		}
	}
	if m.Save != nil {
		t.Save = *m.Save
	}
	if m.Guard != nil {
		window, err := time.ParseDuration(*m.Guard)
		if err != nil || window < 0 || window%time.Minute != 0 {
			return fmt.Errorf("guard takes a duration of whole minutes, or 0 to turn the guard off, not %q", *m.Guard)
		}
		t.Guard = int(window / time.Minute)
	}
	if m.AllowReboot != nil {
		t.AllowReboot = *m.AllowReboot
	}
	if m.StatePoll != nil {
		if t.StatePoll, err = time.ParseDuration(*m.StatePoll); err != nil || t.StatePoll < 0 || t.StatePoll > 0 && t.StatePoll < minStatePoll {
			return fmt.Errorf("state-poll takes a duration of at least %v, or 0 to serve no state, not %q", minStatePoll, *m.StatePoll)
		}
	}
	if m.TLSInsecure != nil {
		t.TLSInsecure = *m.TLSInsecure
	}
	if m.CA != nil {
		t.CA = *m.CA
		if t.CA != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(t.CA)) {
			return fmt.Errorf("ca takes PEM containing at least one certificate")
		}
	}
	if m.CertSHA256 != nil {
		t.CertSHA256 = strings.ToLower(*m.CertSHA256)
		if t.CertSHA256 != "" {
			pin, err := hex.DecodeString(t.CertSHA256)
			if err != nil || len(pin) != sha256.Size {
				return fmt.Errorf("cert-sha256 takes the hex SHA-256 of the DER leaf certificate")
			}
		}
	}
	if t.CA != "" && t.CertSHA256 != "" || t.TLSInsecure && (t.CA != "" || t.CertSHA256 != "") {
		return fmt.Errorf("ca, cert-sha256 and tls-insecure: true are mutually exclusive")
	}
	if m.StateMaxRoutes != nil {
		t.StateMaxRoutes = int(*m.StateMaxRoutes)
	}
	if m.StateMaxBGPPrefixes != nil {
		t.StateMaxBGPPrefixes = int(*m.StateMaxBGPPrefixes)
	}
	if m.APIKeyID != nil {
		if !name.MatchString(*m.APIKeyID) {
			return fmt.Errorf("api-key-id takes letters, digits, '.', '_' and '-', not %q", *m.APIKeyID)
		}
		t.APIKeyID = *m.APIKeyID
	}
	return nil
}

// builtin is a target with the members neither the defaults nor a target
// states.
func builtin() Target {
	return Target{
		Reread: defaultReread, Save: true, Guard: int(defaultGuard / time.Minute), StatePoll: defaultStatePoll,
		StateMaxRoutes: defaultStateMax, StateMaxBGPPrefixes: defaultStateMax, APIKeyID: defaultAPIKeyID,
	}
}

// name is the form of a target's name.
var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (doc Doc) routers() ([]Target, error) {
	if doc.Defaults != nil {
		if err := doc.Defaults.check(&Target{}); err != nil {
			return nil, fmt.Errorf("%s: %w", defaultsName, err)
		}
	}
	out := make([]Target, 0, len(doc.Targets))
	seen := map[string]bool{}
	for i, e := range doc.Targets {
		t := builtin()
		t.Name, t.Address = e.Name, e.Address
		if err := e.Members.over(doc.Defaults).check(&t); err != nil {
			return nil, fmt.Errorf("the target %q: %w", e.Name, err)
		}
		u, err := url.Parse(t.Address)
		switch {
		case !name.MatchString(t.Name):
			return nil, fmt.Errorf("the name of target %d is not letters, digits, '.', '_' and '-'", i+1)
		case seen[t.Name]:
			return nil, fmt.Errorf("the target %s is named twice", t.Name)
		case err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http":
			return nil, fmt.Errorf("the address of %s is not the URL of the router's HTTP API, like https://192.0.2.1", t.Name)
		case u.User != nil:
			return nil, fmt.Errorf("the address of %s holds a user or password, which the settings would show: the API key authenticates", t.Name)
		case u.Scheme == "http" && (t.CA != "" || t.CertSHA256 != ""):
			return nil, fmt.Errorf("the CA or certificate pin of %s requires HTTPS", t.Name)
		}
		seen[t.Name] = true
		out = append(out, t)
	}
	return out, nil
}

// Check validates the defaults and targets without reading any API keys.
func (doc Doc) Check() error {
	_, err := doc.routers()
	return err
}

// Routers are the targets of the doc: each with the members in force, which
// are its own, else those of the defaults, else the built-in ones, and its
// API key from keys.
func (doc Doc) Routers(k Keys) ([]Target, error) {
	out, err := doc.routers()
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].APIKey = k[out[i].Name]; out[i].APIKey == "" {
			return nil, fmt.Errorf("%s has no api-key: state one in the Set, or %q to keep the one the secrets hold", out[i].Name, Redacted)
		}
	}
	return out, nil
}

// Read is the doc a tree of Config states.
func Read(tree *data.Node) (Doc, error) {
	var doc Doc
	if err := json.Unmarshal(data.JSON(tree, false), &doc); err != nil {
		return doc, fmt.Errorf("%s: %w", Config.Module, err)
	}
	return doc, nil
}

// Tree is the tree of Config for the doc.
func Tree(doc Doc) (*data.Node, error) {
	raw, err := json.Marshal(map[string]any{Config.Root.Name: doc})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", Config.Module, err)
	}
	return build(Config, raw)
}

// ParseFile reads a targets file, which holds the doc in the JSON of Config
// without the API keys: one a target states is refused, as the settings would
// show it, and told where the secrets hold it. Its errors quote no value of
// the file.
func ParseFile(raw []byte) (Doc, error) {
	tree, err := build(Config, raw)
	if err != nil {
		return Doc{}, err
	}
	doc, err := Read(tree)
	if err != nil {
		return doc, err
	}
	for _, e := range doc.Targets {
		if e.APIKey != nil {
			return doc, fmt.Errorf("the target %q states an API key, which the settings would show: the secrets hold it as %s%s", e.Name, APIKeyPrefix, e.Name)
		}
	}
	return doc, nil
}

// FileJSON is the targets file of the doc: its JSON in the order of the
// model, without the API keys.
func FileJSON(doc Doc) ([]byte, error) {
	tree, err := Tree(doc.withoutKeys())
	if err != nil {
		return nil, err
	}
	return data.RootJSON(tree, false), nil
}

// withoutKeys is doc without the API keys: as a targets file states it.
func (doc Doc) withoutKeys() Doc {
	return doc.withKeys(func(string) *string { return nil })
}

// withKeys is doc with the API key of each target as key says for it, nil
// for one not stated.
func (doc Doc) withKeys(key func(target string) *string) Doc {
	doc.Targets = slices.Clone(doc.Targets)
	for i := range doc.Targets {
		doc.Targets[i].APIKey = key(doc.Targets[i].Name)
	}
	return doc
}

// Redacted is doc as the gateway serves it: the API key of each target reads
// as Redacted.
func (doc Doc) Redacted() Doc {
	text := Redacted
	return doc.withKeys(func(string) *string { return &text })
}

func value[T any](p *T) T {
	if p != nil {
		return *p
	}
	var zero T
	return zero
}

// checksNoLess conservatively treats a different trust anchor as a different
// identity, even if both modes verify a certificate.
func (m Members) checksNoLess(old Members) bool {
	return value(old.TLSInsecure) || !value(m.TLSInsecure) &&
		value(m.CA) == value(old.CA) && strings.EqualFold(value(m.CertSHA256), value(old.CertSHA256))
}

// Merge returns the doc and the keys a Set leaves, whose tree of Config
// states wanted. An API key that reads as Redacted is the one the secrets
// hold for the target of that name, as long as the router is reached at
// the same address and its certificate is checked no less: else the key
// would go to a host the client chose. A target left without a key is
// refused by Routers.
func Merge(was Doc, had Keys, wanted Doc) (Doc, Keys, error) {
	k := Keys{}
	before := map[string]*Entry{}
	for i := range was.Targets {
		before[was.Targets[i].Name] = &was.Targets[i]
	}
	for i := range wanted.Targets {
		e := &wanted.Targets[i]
		if e.APIKey == nil {
			continue
		}
		if key := *e.APIKey; key != "" && key != Redacted {
			k[e.Name] = key
			continue
		}
		// The key kept is the target's own.
		o, own := before[e.Name]
		if !own || had[e.Name] == "" {
			continue
		}
		if e.Address != o.Address || !e.Members.over(wanted.Defaults).checksNoLess(o.Members.over(was.Defaults)) {
			return Doc{}, k, fmt.Errorf("the api-key of %s is kept only for the router at the same address, with its certificate checked no less: state the key", e.Name)
		}
		k[e.Name] = had[e.Name]
	}
	return wanted.Redacted(), k, nil
}

// build is the tree of s for the JSON of its document.
func build(s *schema.Schema, document []byte) (*data.Node, error) {
	tree, err := data.Build(s.Root, document)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Module, err)
	}
	return tree, nil
}
