// Package vyosfake is an in-memory VyOS HTTP API for tests.
package vyosfake

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	native "github.com/uubk/vyos-gnmi/v2/data"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

const key = "fake-key"

// Router is a fake router. It reads its hooks under its lock while it
// answers a request: a test sets one before the request that is to see it,
// and not while a request that reads it runs.
type Router struct {
	URL, Key string

	// OnConfigure, when set, is called before a change is applied; its
	// error refuses the change with its text.
	OnConfigure func(cmds []native.Command, confirmMinutes int) error
	// AfterConfigure, when set, is called after a change is applied and
	// before it is answered.
	AfterConfigure func()
	// DropConfigure closes the connection after a change is applied,
	// without an answer.
	DropConfigure bool
	// Background makes the router answer every change before it commits
	// it, as VyOS does while a change of its API waits; it does so for a
	// change of "service https" always. Restarting is how many requests
	// after that answer get a 502, as while the API restarts; the next
	// request finds the change committed.
	Background bool
	Restarting int
	// OnConfirm and OnSave, when set, refuse the request with their error.
	OnConfirm, OnSave func() error
	// DropConfirm closes the connection after a confirm stops the timer,
	// without an answer.
	DropConfirm bool
	// OnImage, when set, is called before an image is added; its error
	// refuses the add with its text. DropImage closes the connection after
	// an image is added, without an answer.
	OnImage   func(url string) error
	DropImage bool
	// OnQuery, when set, is called before a GraphQL query is answered.
	OnQuery func(name, args string)

	t       testing.TB
	srv     *httptest.Server
	version string

	mu      sync.Mutex
	doc     map[string]any
	before  map[string]any
	pending bool
	// queued is a change answered before its commit.
	queued     *queuedChange
	minutes    int
	saved      int
	configures int
	down       bool
	graphQL    bool
	queries    map[string]queryAnswer
	queried    int
	// asked counts the queries sent, by queryKey; sent is closed and
	// replaced at each.
	asked map[string]int
	sent  chan struct{}
	// shows are the texts of the show commands the router has, by the
	// words of their path.
	shows map[string]string
	// probed are the texts pings and traceroutes print, by endpoint and
	// host, and probes the probes asked for.
	probed map[string]string
	probes []string
	system *imageState
}

// New serves a router of the version that holds config, the configuration
// in the router's JSON.
func New(t testing.TB, version, config string) *Router {
	t.Helper()
	r := &Router{Key: key, t: t, version: version, graphQL: true, queries: map[string]queryAnswer{}, asked: map[string]int{}, sent: make(chan struct{})}
	r.SetConfig(config)
	r.srv = httptest.NewTLSServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	r.URL = r.srv.URL
	return r
}

// Client returns an HTTP client that trusts the router's certificate.
func (r *Router) Client() *http.Client { return r.srv.Client() }

// Certificate is the router's TLS leaf certificate.
func (r *Router) Certificate() *x509.Certificate { return r.srv.Certificate() }

// RefusingAddr returns a loopback address whose listener is closed: a dial
// to it is refused.
func RefusingAddr(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// Config returns the configuration as the router gives it.
func (r *Router) Config() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.render()
}

func (r *Router) render() string {
	out, err := json.Marshal(shown(r.doc))
	if err != nil {
		panic(err)
	}
	return string(out)
}

// shown is the document as the router prints it: a leaf-list with one
// value is a plain string.
func shown(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, c := range x {
			out[k] = shown(c)
		}
		return out
	case []any:
		if len(x) == 1 {
			return x[0]
		}
	}
	return v
}

// SetConfig makes the router hold config, as a change made by someone else.
func (r *Router) SetConfig(config string) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(config), &doc); err != nil {
		panic("vyosfake: " + err.Error())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.doc = stored(vyos.Pinned().Root, doc)
}

// stored is the document as it is kept: every leaf-list an array.
func stored(s *schema.Node, doc map[string]any) map[string]any {
	out := map[string]any{}
	for name, v := range doc {
		cs := vyos.ChildNative(s, name)
		switch {
		case cs == nil:
			out[name] = v
		case cs.Kind == schema.LeafList:
			if text, ok := v.(string); ok {
				v = []any{text}
			}
			out[name] = v
		case cs.Kind == schema.Container:
			out[name] = stored(cs, v.(map[string]any))
		case cs.Kind == schema.List:
			entries := map[string]any{}
			for key, e := range v.(map[string]any) {
				entries[key] = stored(cs, e.(map[string]any))
			}
			out[name] = entries
		default:
			out[name] = v
		}
	}
	return out
}

// Pending reports whether a commit-confirm timer runs.
func (r *Router) Pending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pending
}

// ConfirmMinutes returns the confirm time of the last change.
func (r *Router) ConfirmMinutes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.minutes
}

// Expire lets the commit-confirm timer fire: the router holds again what
// it held before the change, and drops one it answered before committing.
func (r *Router) Expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queued = nil
	if r.pending {
		r.doc, r.pending = r.before, false
	}
}

// Saved returns how often the configuration was saved.
func (r *Router) Saved() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saved
}

// Configures returns how many changes were asked for.
func (r *Router) Configures() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.configures
}

// SetDown makes the router drop every connection, or serve again.
func (r *Router) SetDown(down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.down = down
}

// Apply makes the change the commands describe, as one commit.
func (r *Router) Apply(cmds []native.Command, confirmMinutes int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.apply(cmds, confirmMinutes)
}

func (r *Router) apply(cmds []native.Command, confirmMinutes int) error {
	next := clone(r.doc).(map[string]any)
	for _, c := range cmds {
		if c.Delete {
			remove(next, c.Path)
			continue
		}
		if err := set(vyos.Pinned().Root, next, c.Path, c.Path); err != nil {
			return err
		}
	}
	r.before, r.doc = r.doc, next
	r.pending = confirmMinutes > 0
	r.minutes = confirmMinutes
	return nil
}

func clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, c := range x {
			out[k] = clone(c)
		}
		return out
	case []any:
		return append([]any(nil), x...)
	}
	return v
}

func remove(doc map[string]any, path []string) {
	for i, name := range path {
		if i == len(path)-1 {
			delete(doc, name)
			return
		}
		next, ok := doc[name].(map[string]any)
		if !ok {
			return
		}
		doc = next
	}
}

func invalidPath(full []string) error {
	return fmt.Errorf("Configuration path: [%s] is not valid\n\nSet failed\n", strings.Join(full, " ")) //nolint:staticcheck // the router's text
}

// set applies "set path" below the schema node s, as the router does.
func set(s *schema.Node, doc map[string]any, path, full []string) error {
	if len(path) == 0 {
		return nil
	}
	cs := vyos.ChildNative(s, path[0])
	if cs == nil {
		return invalidPath(full)
	}
	name, rest := path[0], path[1:]
	switch cs.Kind {
	case schema.Container:
		child, ok := doc[name].(map[string]any)
		if !ok {
			child = map[string]any{}
			doc[name] = child
		}
		return set(cs, child, rest, full)
	case schema.List:
		if len(rest) == 0 {
			return invalidPath(full)
		}
		entries, ok := doc[name].(map[string]any)
		if !ok {
			entries = map[string]any{}
			doc[name] = entries
		}
		entry, ok := entries[rest[0]].(map[string]any)
		if !ok {
			entry = map[string]any{}
			entries[rest[0]] = entry
		}
		return set(cs, entry, rest[1:], full)
	case schema.Flag:
		if len(rest) != 0 {
			return invalidPath(full)
		}
		doc[name] = map[string]any{}
	case schema.Leaf, schema.LeafList:
		if len(rest) != 1 {
			return invalidPath(full)
		}
		// VyOS 2026.11.26-0016-rolling takes no quote in a value.
		for quote, name := range map[string]string{`"`: "double", "'": "single"} {
			if strings.Contains(rest[0], quote) {
				return fmt.Errorf("Cannot use the %s quote (%s) character in a value string\nValue validation failed\nSet failed\n", name, quote) //nolint:staticcheck // the router's text
			}
		}
		if _, err := cs.Type.Canonical(rest[0]); err != nil {
			return errors.New("Value validation failed\nSet failed\n") //nolint:staticcheck // the router's text
		}
		if cs.Kind == schema.Leaf {
			doc[name] = rest[0]
			return nil
		}
		values, _ := doc[name].([]any)
		for _, v := range values {
			if v == rest[0] {
				return nil
			}
		}
		doc[name] = append(values, rest[0])
	}
	return nil
}

func (r *Router) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down {
		drop(w)
		return
	}
	if r.queued != nil {
		if r.Restarting > 0 {
			r.Restarting--
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html><head><title>502 Bad Gateway</title></head></html>"))
			return
		}
		q := r.queued
		r.queued = nil
		if err := r.apply(q.cmds, q.minutes); err != nil {
			r.t.Errorf("vyosfake: the change committed in the background fails: %v", err)
		}
	}
	switch req.URL.Path {
	case "/info":
		succeed(w, map[string]string{"version": r.version, "hostname": "vyos", "banner": ""})
		return
	case "/graphql":
		r.graphql(w, req)
		return
	}
	if !r.accepts(req.FormValue("key")) {
		fail(w, http.StatusUnauthorized, "Valid API key is required")
		return
	}
	body := []byte(req.FormValue("data"))
	switch req.URL.Path {
	case "/retrieve":
		r.retrieve(w, body)
	case "/configure":
		r.configure(w, body)
	case "/config-file":
		r.configFile(w, body)
	case "/show":
		r.show(w, body)
	case "/image":
		r.image(w, body)
	case "/reboot":
		r.reboot(w, body)
	case pingPath, traceroutePath:
		r.probe(w, req.URL.Path, body)
	default:
		fail(w, http.StatusNotFound, "Not Found")
	}
}

func (r *Router) retrieve(w http.ResponseWriter, body []byte) {
	var q struct {
		Op   string   `json:"op"`
		Path []string `json:"path"`
	}
	if err := json.Unmarshal(body, &q); err != nil || q.Op != "showConfig" || len(q.Path) != 0 {
		fail(w, http.StatusBadRequest, "the fake answers showConfig of the whole configuration only")
		return
	}
	succeed(w, shown(r.doc))
}

func (r *Router) configure(w http.ResponseWriter, body []byte) {
	var q struct {
		Commands []struct {
			Op   string   `json:"op"`
			Path []string `json:"path"`
		} `json:"commands"`
		ConfirmTime int `json:"confirm_time"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	r.configures++
	if r.pending {
		fail(w, http.StatusBadRequest, "Another confirm is pending")
		return
	}
	var cmds []native.Command
	for _, c := range q.Commands {
		cmds = append(cmds, native.Command{Delete: c.Op == "delete", Path: c.Path})
	}
	if r.OnConfigure != nil {
		r.mu.Unlock()
		err := r.OnConfigure(cmds, q.ConfirmTime)
		r.mu.Lock()
		if err != nil {
			// VyOS 2026.11.26-0016-rolling starts the commit-confirm
			// timer although the commit fails.
			if q.ConfirmTime > 0 && strings.Contains(err.Error(), "Commit failed") {
				r.before, r.pending, r.minutes = r.doc, true, q.ConfirmTime
			}
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if r.Background || slices.ContainsFunc(cmds, func(c native.Command) bool { return len(c.Path) >= 2 && c.Path[0] == "service" && c.Path[1] == "https" }) {
		r.queued = &queuedChange{cmds: cmds, minutes: q.ConfirmTime}
		succeed(w, "Requested HTTP API server configuration change; commit will be called in the background")
		return
	}
	if err := r.apply(cmds, q.ConfirmTime); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.AfterConfigure != nil {
		r.mu.Unlock()
		r.AfterConfigure()
		r.mu.Lock()
	}
	if r.DropConfigure {
		drop(w)
		return
	}
	succeed(w, "")
}

// accepts reports whether the router takes key: one of its "service https
// api keys", or Key while it holds none.
func (r *Router) accepts(key string) bool {
	var ids any = r.doc
	for _, name := range []string{"service", "https", "api", "keys", "id"} {
		m, _ := ids.(map[string]any)
		ids = m[name]
	}
	entries, _ := ids.(map[string]any)
	if len(entries) == 0 {
		return key == r.Key
	}
	for _, e := range entries {
		if m, ok := e.(map[string]any); ok && m["key"] == key {
			return true
		}
	}
	return false
}

type queuedChange struct {
	cmds    []native.Command
	minutes int
}

func (r *Router) configFile(w http.ResponseWriter, body []byte) {
	var q struct {
		Op string `json:"op"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	switch q.Op {
	case "confirm":
		if r.OnConfirm != nil {
			if err := r.OnConfirm(); err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if !r.pending {
			succeed(w, "No confirm pending\n")
			return
		}
		r.pending = false
		if r.DropConfirm {
			drop(w)
			return
		}
		succeed(w, "Reload timer stopped\n")
	case "save":
		if r.OnSave != nil {
			if err := r.OnSave(); err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		r.saved++
		succeed(w, "Saving configuration\n")
	default:
		fail(w, http.StatusBadRequest, "'"+q.Op+"' is not a valid operation")
	}
}

func succeed(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": v, "error": nil})
}

func fail(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "data": nil, "error": text})
}

// drop closes the connection without an answer.
func drop(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		conn.Close()
	}
}
