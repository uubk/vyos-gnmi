package vyosapi_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const version = "2026.11.26-0016-rolling"

func setup(t *testing.T, config string) (*vyosfake.Router, *vyosapi.Client) {
	t.Helper()
	r := vyosfake.New(t, version, config)
	return r, vyosapi.New(r.URL, r.Key, r.Client())
}

func set(path ...string) native.Command    { return native.Command{Path: path} }
func remove(path ...string) native.Command { return native.Command{Delete: true, Path: path} }

func TestVersion(t *testing.T) {
	_, c := setup(t, `{}`)
	got, err := c.Version(context.Background())
	if err != nil || got != version {
		t.Errorf("Version = %q, %v", got, err)
	}
}

func TestConfig(t *testing.T) {
	_, c := setup(t, `{"system":{"host-name":"r1"}}`)
	got, err := c.Config(context.Background())
	if err != nil || string(got) != `{"system":{"host-name":"r1"}}` {
		t.Errorf("Config = %s, %v", got, err)
	}
	_, c = setup(t, `{}`)
	if got, err = c.Config(context.Background()); err != nil || string(got) != `{}` {
		t.Errorf("empty Config = %s, %v", got, err)
	}
}

func TestConfigure(t *testing.T) {
	ctx := context.Background()
	r, c := setup(t, `{"system":{"host-name":"r1"}}`)
	odd := "a b c #d\nü"
	_, err := c.Configure(ctx, []native.Command{
		remove("system", "host-name"),
		set("interfaces", "dummy", "dum0", "description", odd),
		set("interfaces", "dummy", "dum0", "address", "10.0.0.1/24"),
		set("interfaces", "dummy", "dum0", "address", "10.0.0.2/24"),
		set("service", "ssh"),
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"interfaces":{"dummy":{"dum0":{"address":["10.0.0.1/24","10.0.0.2/24"],"description":"a b c #d\nü"}}},"service":{"ssh":{}},"system":{}}`
	if got := r.Config(); got != want {
		t.Errorf("config = %s\nwant     %s", got, want)
	}
	if r.Pending() {
		t.Error("a timer runs without confirm time")
	}
	if background, err := c.Configure(ctx, []native.Command{set("system", "host-name", "r2")}, 2); err != nil || background {
		t.Fatalf("background %v, err %v", background, err)
	}
	if !r.Pending() || r.ConfirmMinutes() != 2 {
		t.Errorf("pending = %v, minutes = %d", r.Pending(), r.ConfirmMinutes())
	}
	if stopped, err := c.Confirm(ctx); err != nil || !stopped || r.Pending() {
		t.Errorf("Confirm: stopped %v, %v, pending = %v", stopped, err, r.Pending())
	}
	if stopped, err := c.Confirm(ctx); err != nil || stopped {
		t.Errorf("Confirm with nothing pending: stopped %v, %v", stopped, err)
	}
	r.Background = true
	if background, err := c.Configure(ctx, []native.Command{set("system", "host-name", "r3")}, 0); err != nil || !background {
		t.Errorf("background %v, err %v", background, err)
	}
}

func TestRefused(t *testing.T) {
	ctx := context.Background()
	r, c := setup(t, `{}`)
	var apiErr *vyosapi.Error
	_, err := c.Configure(ctx, []native.Command{set("interfaces", "ethernet", "eth1", "mtu", "7")}, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || apiErr.CommitFailed || !strings.Contains(apiErr.Message, "Set failed") {
		t.Errorf("invalid value: %v", err)
	}
	_, err = c.Configure(ctx, []native.Command{set("system", "host-name", `a"b`)}, 0)
	if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Message, "double quote") {
		t.Errorf("double quote: %v", err)
	}
	_, err = c.Configure(ctx, []native.Command{set("nonsense", "x")}, 0)
	if !errors.As(err, &apiErr) || apiErr.CommitFailed || !strings.Contains(apiErr.Message, "is not valid") {
		t.Errorf("invalid path: %v", err)
	}
	r.OnConfigure = func([]native.Command, int) error {
		return errors.New("[ interfaces dummy dum5 ]\nVRF does not exist!\nCommit failed\n")
	}
	_, err = c.Configure(ctx, []native.Command{set("system", "host-name", "x")}, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !apiErr.CommitFailed {
		t.Errorf("commit failure: %v", err)
	}
	if r.Config() != `{}` {
		t.Errorf("a refused change left %s", r.Config())
	}
}

func TestWrongKey(t *testing.T) {
	r, _ := setup(t, `{}`)
	c := vyosapi.New(r.URL, "wrong", r.Client())
	var apiErr *vyosapi.Error
	if _, err := c.Config(context.Background()); !errors.As(err, &apiErr) || apiErr.Status != 401 {
		t.Errorf("err = %v", err)
	}
}

func TestDown(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetDown(true)
	var apiErr *vyosapi.Error
	if _, err := c.Config(context.Background()); err == nil || errors.As(err, &apiErr) {
		t.Errorf("err = %v", err)
	}
}

func TestSave(t *testing.T) {
	r, c := setup(t, `{}`)
	if err := c.Save(context.Background()); err != nil || r.Saved() != 1 {
		t.Errorf("Save: %v, saved %d", err, r.Saved())
	}
}

func TestCancelled(t *testing.T) {
	_, c := setup(t, `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := c.Config(ctx); !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestShow(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetShow("dhcp server leases", "IP Address\n----------\n192.0.2.1\n")
	got, err := c.Show(context.Background(), []string{"dhcp", "server", "leases"})
	if err != nil || got != "IP Address\n----------\n192.0.2.1\n" {
		t.Errorf("text = %q, %v", got, err)
	}
	// A command the router does not have.
	_, err = c.Show(context.Background(), []string{"nonsense"})
	var e *vyosapi.Error
	if !errors.As(err, &e) || e.Status != 400 || !strings.Contains(e.Message, "Invalid command") || !strings.Contains(err.Error(), "show nonsense") {
		t.Errorf("unknown command: %v", err)
	}
	if r.Configures() != 0 {
		t.Errorf("%d changes asked of the router", r.Configures())
	}
}

// echoKey is a key with characters that JSON escapes, so that it is written
// differently once and twice inside a JSON string.
const echoKey = `k"e\y-secret-1234567`

// TestKeyNotEchoed has a router echo the request, key and all, in an answer
// that is no success: the error does not hold the key in any form.
func TestKeyNotEchoed(t *testing.T) {
	type echo func(w http.ResponseWriter, body []byte, query string)
	asJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	rest := func(c *vyosapi.Client) error { _, err := c.Config(context.Background()); return err }
	query := func(c *vyosapi.Client) error {
		_, err := c.Query(context.Background(), "ShowVersion", "")
		return err
	}
	result := func(fields map[string]any) map[string]any {
		r := map[string]any{"success": false, "errors": nil, "op_mode_error": nil, "data": nil}
		maps.Copy(r, fields)
		return map[string]any{"data": map[string]any{"ShowVersion": r}}
	}
	cases := []struct {
		name string
		call func(*vyosapi.Client) error
		echo echo
	}{
		{"REST text with an error status", rest, func(w http.ResponseWriter, body []byte, _ string) {
			http.Error(w, string(body), http.StatusBadRequest)
		}},
		{"REST error", rest, func(w http.ResponseWriter, body []byte, _ string) {
			asJSON(w, http.StatusBadRequest, map[string]any{"success": false, "data": nil, "error": string(body)})
		}},
		{"REST answer without error", rest, func(w http.ResponseWriter, body []byte, _ string) {
			asJSON(w, http.StatusOK, map[string]any{"success": false, "data": string(body), "error": nil})
		}},
		{"GraphQL text with an error status", query, func(w http.ResponseWriter, body []byte, _ string) {
			http.Error(w, string(body), http.StatusBadRequest)
		}},
		{"GraphQL errors with an error status", query, func(w http.ResponseWriter, _ []byte, q string) {
			asJSON(w, http.StatusBadRequest, map[string]any{"errors": []any{map[string]any{"message": q}}})
		}},
		{"GraphQL op-mode error", query, func(w http.ResponseWriter, _ []byte, q string) {
			asJSON(w, http.StatusOK, result(map[string]any{"errors": []string{"op_mode_error"}, "op_mode_error": map[string]any{"name": q, "message": q, "vyos_code": 2001}}))
		}},
		{"GraphQL errors of the query", query, func(w http.ResponseWriter, _ []byte, q string) {
			asJSON(w, http.StatusOK, result(map[string]any{"errors": []string{q}}))
		}},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var doc struct {
				Query string `json:"query"`
			}
			_ = json.Unmarshal(body, &doc)
			c.echo(w, body, doc.Query)
		}))
		err := c.call(vyosapi.New(srv.URL, echoKey, srv.Client()))
		srv.Close()
		switch {
		case err == nil:
			t.Errorf("%s: no error", c.name)
		case strings.Contains(err.Error(), "secret-1234567"):
			t.Errorf("%s: the key is in the error: %v", c.name, err)
		case !strings.Contains(err.Error(), "[API key]"):
			t.Errorf("%s: no marker in the error: %v", c.name, err)
		}
	}
}

// TestEmptyKeyNotRedacted: without a key the router's text is as it was.
func TestEmptyKeyNotRedacted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no such thing", http.StatusBadRequest)
	}))
	defer srv.Close()
	_, err := vyosapi.New(srv.URL, "", srv.Client()).Config(context.Background())
	var e *vyosapi.Error
	if !errors.As(err, &e) || strings.TrimSpace(e.Message) != "no such thing" {
		t.Errorf("err = %v", err)
	}
}

// TestRedirectNotFollowed: a redirect is a refusal, and the request, which
// carries the key, goes nowhere else.
func TestRedirectNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := vyosapi.New(srv.URL, "secret-1234567", srv.Client())
	calls := map[string]func() error{
		"REST":    func() error { _, err := c.Config(context.Background()); return err },
		"GraphQL": func() error { _, err := c.Query(context.Background(), "ShowVersion", ""); return err },
	}
	for name, call := range calls {
		var e *vyosapi.Error
		if err := call(); !errors.As(err, &e) || e.Status != http.StatusTemporaryRedirect {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if n := elsewhere.Load(); n != 0 {
		t.Errorf("%d requests followed the redirect", n)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestUnreached: a change is unreached only when every attempt failed while
// its connection was made, in the dial or in the verification of the
// router's certificate. Whatever failed once a connection was had may have
// reached the router.
func TestUnreached(t *testing.T) {
	r := vyosfake.New(t, version, `{}`)
	trusting := r.Client().Transport
	slowDial := trusting.(*http.Transport).Clone()
	slowDial.DialContext = (&net.Dialer{Timeout: time.Nanosecond}).DialContext
	// An empty pool trusts nothing, and is verified without the system.
	untrusting := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}
	untrusted := httptest.NewUnstartedServer(http.NotFoundHandler())
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	untrusted.StartTLS()
	defer untrusted.Close()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	down := vyosfake.New(t, version, `{}`)
	down.SetDown(true)
	silent := vyosfake.New(t, version, `{}`)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	silent.OnConfigure = func([]native.Command, int) error {
		<-release
		return nil
	}
	// A connection had, then a dial that fails: the stub stands in for
	// net/http's retry after an attempt on a kept connection, which cannot be
	// produced reliably.
	connectedFirst := roundTrip(func(req *http.Request) (*http.Response, error) {
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.GotConn != nil {
			trace.GotConn(httptrace.GotConnInfo{Reused: true})
		}
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	})
	past, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, c := range []struct {
		name      string
		url       string
		transport http.RoundTripper
		timeout   time.Duration
		ctx       context.Context
		want      bool
	}{
		{"refused", "https://" + vyosfake.RefusingAddr(t), trusting, 0, nil, true},
		{"the dialer's timeout", r.URL, slowDial, 0, nil, true},
		{"an unknown certificate", untrusted.URL, untrusting, 0, nil, true},
		{"no TLS", "https://" + plain.Listener.Addr().String(), trusting, 0, nil, false},
		{"closed without an answer", down.URL, trusting, 0, nil, false},
		{"no answer in time", silent.URL, trusting, 50 * time.Millisecond, nil, false},
		{"the context ended before", r.URL, trusting, 0, past, false},
		{"a connection before the dial", r.URL, connectedFirst, 0, nil, false},
	} {
		ctx := c.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if c.timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.timeout)
			defer cancel()
		}
		client := vyosapi.New(c.url, r.Key, &http.Client{Transport: c.transport})
		_, err := client.Configure(ctx, []native.Command{set("system", "host-name", "r2")}, 0)
		var urlErr *url.Error
		if !errors.As(err, &urlErr) {
			t.Errorf("%s: err = %v, want a transport error", c.name, err)
		}
		if got := vyosapi.Unreached(err); got != c.want {
			t.Errorf("%s: Unreached(%v) = %v, want %v", c.name, err, got, c.want)
		}
	}
}
