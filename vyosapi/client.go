// Package vyosapi is a client of the HTTP API of a VyOS router.
package vyosapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	native "github.com/uubk/vyos-gnmi/v2/data"
)

// requestTimeout bounds one request; a commit that restarts services takes
// its time.
const requestTimeout = 5 * time.Minute

// imageTimeout bounds the add of a system image, which the router answers
// once it has downloaded and installed it. The router's nginx gives up on
// its API after 600 s (proxy_read_timeout of 2026.11.26-0016-rolling).
const imageTimeout = 11 * time.Minute

// KeyRefusedCause is what a refused key is logged as.
const KeyRefusedCause = "API key refused"

const (
	commitFailed = "Commit failed"
	// confirmPending is how the router refuses a commit while another one
	// waits for its confirm.
	confirmPending = "Another confirm is pending"
	// inBackground is in the answer to a change of the API's own
	// configuration: VyOS 2026.11.26-0016-rolling answers first and
	// commits afterwards, restarting the API.
	inBackground = "in the background"
	// noConfirmPending answers a confirm when no commit waits for one.
	noConfirmPending = "No confirm pending"
	// keyMarker stands for the API key in the router's text.
	keyMarker = "[API key]"
	// dialOp is the net.OpError.Op of a connection that cannot be made.
	dialOp = "dial"
)

type Client struct {
	baseURL string
	// mu guards key and keyForms, which SetKey changes.
	mu  sync.RWMutex
	key string
	// keyForms are the key as it is and as a request carries it inside a
	// JSON string, once and twice escaped; longest first.
	keyForms []string
	http     *http.Client
	// slow is http with the timeout of the add of an image.
	slow *http.Client
}

// New returns a client for the API at baseURL, like https://192.0.2.1.
// httpClient may be nil; without a Timeout of its own, a request is bounded
// by requestTimeout. Redirects are not followed: a request carries the key
// in its body, which net/http sends again to wherever a 307 or 308 points;
// a redirect is an *Error.
func New(baseURL, key string, httpClient *http.Client) *Client {
	var hc http.Client
	if httpClient != nil {
		hc = *httpClient
	}
	if hc.Timeout == 0 {
		hc.Timeout = requestTimeout
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	slow := hc
	slow.Timeout = imageTimeout
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), key: key, keyForms: keyForms(key), http: &hc, slow: &slow}
}

// SetKey makes the requests from now on carry key.
func (c *Client) SetKey(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.keyForms = key, keyForms(key)
}

// Key is the key requests carry.
func (c *Client) Key() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.key
}

func keyForms(key string) []string {
	if key == "" {
		return nil
	}
	forms := []string{key}
	for range 2 {
		last := forms[len(forms)-1]
		// A string always encodes.
		quoted, _ := json.Marshal(last)
		form := string(quoted[1 : len(quoted)-1])
		if form == last {
			break
		}
		forms = append(forms, form)
	}
	slices.Reverse(forms)
	return forms
}

// redact replaces the key in text from the router, should it echo the
// request.
func (c *Client) redact(text string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, form := range c.keyForms {
		text = strings.ReplaceAll(text, form, keyMarker)
	}
	return text
}

// refusal is the *Error of an answer of the router.
func (c *Client) refusal(status int, message string) *Error {
	return &Error{
		Status: status, Message: c.redact(message),
		CommitFailed: strings.Contains(message, commitFailed), ConfirmPending: strings.Contains(message, confirmPending),
	}
}

// Error is an answer in which the router refuses the request.
type Error struct {
	// Status is the HTTP status.
	Status int
	// Message is the router's text, the key replaced in it.
	Message string
	// GraphQL says that the answer is of the GraphQL endpoint.
	GraphQL bool
	// CommitFailed says that the router took the commands and failed to
	// commit them; ConfirmPending that it refused them while another
	// commit waits for its confirm. Both are read from the router's text
	// before the key is replaced in it.
	CommitFailed, ConfirmPending bool
}

func (e *Error) Error() string {
	return fmt.Sprintf("router answered %d: %s", e.Status, strings.TrimSpace(e.Message))
}

// KeyRefused reports whether the router refused the API key.
func (e *Error) KeyRefused() bool { return e.Status == http.StatusUnauthorized }

// NoGraphQL reports whether the router has no GraphQL API: VyOS
// 2026.11.26-0016-rolling answers 404 at /graphql without it.
func (e *Error) NoGraphQL() bool { return e.GraphQL && e.Status == http.StatusNotFound }

// unreachedError is a request that never reached the router.
type unreachedError struct{ err error }

func (e *unreachedError) Error() string { return e.err.Error() }
func (e *unreachedError) Unwrap() error { return e.err }

// Unreached reports whether err is of a request that never reached the
// router: no attempt of it got a connection, and the last failed in the dial
// or in the verification of the router's certificate. Any other failure may
// have come after the request was written.
func Unreached(err error) bool {
	var u *unreachedError
	return errors.As(err, &u)
}

// send makes the request. net/http tries a request again on a new
// connection after one that failed, so the error of the last attempt does
// not tell whether an earlier one reached the router:
// whether any got a connection is traced. That rests on the transport
// reporting a connection (GotConn) before it writes on it, as the HTTP/1
// and HTTP/2 transports of net/http do; a client given to New with another
// transport must do the same.
func (c *Client) send(hc *http.Client, req *http.Request) (*http.Response, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	resp, err := hc.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err == nil || connected.Load() {
		return resp, err
	}
	var opErr *net.OpError
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &opErr) && opErr.Op == dialOp || errors.As(err, &certErr) {
		return nil, &unreachedError{err}
	}
	return nil, err
}

type answer struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   *string         `json:"error"`
}

// Version returns the version of the image the router runs.
func (c *Client) Version(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/info?version=true", nil)
	if err != nil {
		return "", fmt.Errorf("version of the router: %w", err)
	}
	raw, err := c.do(c.http, req)
	if err != nil {
		return "", fmt.Errorf("version of the router: %w", err)
	}
	var info struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return "", fmt.Errorf("version of the router: %w", err)
	}
	return info.Version, nil
}

// Config returns the whole configuration as the router's JSON.
func (c *Client) Config(ctx context.Context) ([]byte, error) {
	raw, err := c.post(ctx, "/retrieve", map[string]any{"op": "showConfig", "path": []string{}})
	if err != nil {
		return nil, fmt.Errorf("read configuration: %w", err)
	}
	return raw, nil
}

type command struct {
	Op   string   `json:"op"`
	Path []string `json:"path"`
}

// Configure sends the commands as one change, which the router commits or
// refuses as a whole. confirmMinutes above 0 starts the commit-confirm
// timer: the router reverts the change unless Confirm follows in time.
// background says that the router commits the change after this answer:
// its outcome is not known yet, and the timer starts when the commit ends.
func (c *Client) Configure(ctx context.Context, cmds []native.Command, confirmMinutes int) (background bool, err error) {
	body := struct {
		Commands    []command `json:"commands"`
		ConfirmTime int       `json:"confirm_time,omitempty"`
	}{ConfirmTime: confirmMinutes}
	for _, cmd := range cmds {
		op := "set"
		if cmd.Delete {
			op = "delete"
		}
		body.Commands = append(body.Commands, command{Op: op, Path: cmd.Path})
	}
	raw, err := c.post(ctx, "/configure", body)
	if err != nil {
		return false, fmt.Errorf("configure: %w", err)
	}
	return strings.Contains(string(raw), inBackground), nil
}

// Confirm stops the commit-confirm timer. stopped is false when none ran:
// no commit waited for a confirm.
func (c *Client) Confirm(ctx context.Context) (stopped bool, err error) {
	raw, err := c.post(ctx, "/config-file", map[string]string{"op": "confirm"})
	if err != nil {
		return false, fmt.Errorf("confirm: %w", err)
	}
	return !strings.Contains(string(raw), noConfirmPending), nil
}

// Save writes the running configuration to the router's boot configuration.
func (c *Client) Save(ctx context.Context) error {
	if _, err := c.post(ctx, "/config-file", map[string]string{"op": "save"}); err != nil {
		return fmt.Errorf("save: %w", err)
	}
	return nil
}

// Show runs the op-mode command "show" with the path and returns the text
// it prints. A command the router does not have is an *Error.
func (c *Client) Show(ctx context.Context, path []string) (string, error) {
	raw, err := c.post(ctx, "/show", map[string]any{"op": "show", "path": path})
	if err != nil {
		return "", fmt.Errorf("show %s: %w", strings.Join(path, " "), err)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", fmt.Errorf("show %s: the answer is no text", strings.Join(path, " "))
	}
	return text, nil
}

// post sends data as the form the API takes and returns the "data" of the
// answer.
func (c *Client) post(ctx context.Context, endpoint string, data any) (json.RawMessage, error) {
	return c.postWith(ctx, c.http, endpoint, data)
}

func (c *Client) postWith(ctx context.Context, hc *http.Client, endpoint string, data any) (json.RawMessage, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("data", string(encoded)); err != nil {
		return nil, err
	}
	if err := form.WriteField("key", c.Key()); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	return c.do(hc, req)
}

func (c *Client) do(hc *http.Client, req *http.Request) (json.RawMessage, error) {
	resp, err := c.send(hc, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		if resp.StatusCode >= http.StatusMultipleChoices {
			return nil, c.refusal(resp.StatusCode, string(raw))
		}
		return nil, fmt.Errorf("answer is no JSON: %w", err)
	}
	if !a.Success || resp.StatusCode >= http.StatusMultipleChoices {
		message := string(raw)
		if a.Error != nil {
			message = *a.Error
		}
		return nil, c.refusal(resp.StatusCode, message)
	}
	return a.Data, nil
}
