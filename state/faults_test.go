package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/testkit"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

func TestPollerCauses(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&vyosapi.Error{Status: 401, Message: "invalid API key"}, "cause=API key refused"},
		{&vyosapi.Error{Status: 404, Message: `{"detail":"Not Found"}`, GraphQL: true}, "cause=GraphQL is not enabled on the router (set service https api graphql)"},
		{&vyosapi.QueryError{Query: "ShowX", Name: "DataUnavailable", Message: "nothing"}, "cause=query ShowX: DataUnavailable: nothing"},
		{&vyosapi.Error{Status: 502, Message: "<html>\n<head><title>502 Bad Gateway</title></head>\n</html>"}, "cause=router answered 502: <html>"},
	} {
		r := newPollRig(t, 1)
		r.answer(c.err)
		r.start()
		r.morePolls(3)
		if n := r.log.count(c.want); n != 1 || r.log.count("WARN") != 1 {
			t.Errorf("%v: log:\n%s", c.err, r.log.all())
		}
		if r.snapshot() != nil {
			t.Errorf("%v: data served", c.err)
		}
	}
}

// queryFailure is the error of a query through a client with the transport
// and ctx, to a router at u.
func queryFailure(ctx context.Context, u string, transport http.RoundTripper) error {
	_, err := vyosapi.New(u, "key", &http.Client{Transport: transport}).Query(ctx, "ShowX", "")
	return err
}

// connectionRefused is the error of a query to a port that takes no
// connection.
func connectionRefused(t *testing.T) error {
	t.Helper()
	return queryFailure(context.Background(), "http://"+vyosfake.RefusingAddr(t), http.DefaultTransport)
}

func TestRouterCause(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"key refused", &vyosapi.Error{Status: 401, Message: "invalid API key"}, "API key refused"},
		{"no GraphQL", &vyosapi.Error{Status: 404, Message: `{"detail":"Not Found"}`, GraphQL: true}, "GraphQL is not enabled on the router (set service https api graphql)"},
		{"API restarts", fmt.Errorf("query ShowX: %w", &vyosapi.Error{Status: 502, Message: "<html>\n<title>502 Bad Gateway</title>"}), "router answered 502: <html>"},
		{"API unavailable", &vyosapi.Error{Status: 503, Message: "down"}, "router answered 503: down"},
		{"API timeout", &vyosapi.Error{Status: 504, Message: "late"}, "router answered 504: late"},
		{"TLS", fmt.Errorf("query ShowX: %w", &url.Error{Op: "Post", URL: "https://192.0.2.1/graphql", Err: errors.New("tls: bad certificate")}), `Post "https://192.0.2.1/graphql": tls: bad certificate`},
		{"query not answered in time", fmt.Errorf("query ShowX: %w", &url.Error{Op: "Post", URL: "https://192.0.2.1/graphql", Err: context.DeadlineExceeded}), ""},
		{"a show command the router lacks", &vyosapi.Error{Status: 404, Message: "Not Found"}, ""},
		{"a query the router lacks", &vyosapi.Error{Status: 400, Message: "Cannot query field"}, ""},
		{"a query the router fails", &vyosapi.Error{Status: 500, Message: "Internal Server Error"}, ""},
		{"op-mode error", &vyosapi.QueryError{Query: "ShowX", Name: "DataUnavailable"}, ""},
		{"an answer that does not parse", errors.New("ShowX: the answer is no list"), ""},
		{"no answer within the poll", context.DeadlineExceeded, ""},
	} {
		if got := routerCause(c.err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// keptFirst reports a connection, then has transport make the request: as
// net/http's retry on a new connection after an attempt on a kept one.
type keptFirst struct{ transport http.RoundTripper }

func (k keptFirst) RoundTrip(req *http.Request) (*http.Response, error) {
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.GotConn != nil {
		trace.GotConn(httptrace.GotConnInfo{Reused: true})
	}
	return k.transport.RoundTrip(req)
}

// TestRouterCauseOfTransport classifies the errors a client gives when it
// cannot connect: refused, the dialer's timeout, and a poll that ends while
// the connection is made, which net/http answers with the bare context
// error. After an attempt on a kept connection the dialer's timeout is the
// area's own.
func TestRouterCauseOfTransport(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	slowDial := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Nanosecond}).DialContext}
	past, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, c := range []struct {
		name string
		err  error
		wide bool
	}{
		{"connection refused", connectionRefused(t), true},
		{"dialer's timeout", queryFailure(context.Background(), srv.URL, slowDial), true},
		{"the poll's time over", queryFailure(past, srv.URL, http.DefaultTransport), false},
		{"refused after a kept connection", queryFailure(context.Background(), "http://"+vyosfake.RefusingAddr(t), keptFirst{http.DefaultTransport}), true},
		{"dialer's timeout after a kept connection", queryFailure(context.Background(), srv.URL, keptFirst{slowDial}), false},
	} {
		got := routerCause(c.err)
		if (got != "") != c.wide || strings.Contains(got, "ShowX") {
			t.Errorf("%s: %v gives the cause %q", c.name, c.err, got)
		}
	}
}

// TestPollerRouterFaults: a cause that keeps areas from being read is
// logged once while any area has it, and the fault's end once when no area
// has a cause of the router any more; what fails one area is logged for it.
func TestPollerRouterFaults(t *testing.T) {
	log := &logRecorder{}
	logger := slog.New(log)
	faults := NewRouterFaults(logger)
	var mu sync.Mutex
	answers := map[string]error{}
	polls := map[string]int{}
	areas := []string{"a", "b", "c"}
	ctx, cancel := context.WithCancel(context.Background())
	var running sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		running.Wait()
	})
	for _, name := range areas {
		read := func(context.Context, Querier, *data.Node) (*data.Node, []string, error) {
			mu.Lock()
			defer mu.Unlock()
			polls[name]++
			if err := answers[name]; err != nil {
				return nil, nil, err
			}
			tree, err := data.Build(testSchema.Root, []byte(`{"test-oper":{"n":1}}`))
			return tree, nil, err
		}
		p := NewPoller(Area{Name: name, Schema: testSchema, Every: 1, Read: read}, &stubQuerier{}, testBase, logger, faults, time.Now)
		running.Go(func() { p.Run(ctx) })
	}
	// answer sets what each area is answered, and waits until each has been
	// polled with it a few times.
	answer := func(a, b, c error) {
		t.Helper()
		mu.Lock()
		answers = map[string]error{"a": a, "b": b, "c": c}
		target := map[string]int{}
		for _, name := range areas {
			// The poll in progress may have read the answer before.
			target[name] = polls[name] + 4
		}
		mu.Unlock()
		testkit.Eventually(t, "polls", func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, name := range areas {
				if polls[name] < target[name] {
					return false
				}
			}
			return true
		})
	}
	check := func(what string, counts map[string]int) {
		t.Helper()
		for text, want := range counts {
			if n := log.count(text); n != want {
				t.Errorf("%s: %d records of %q, want %d:\n%s", what, n, text, want, log.all())
			}
		}
	}
	const (
		keyLine     = "WARN cannot read the state cause=API key refused"
		restartLine = "WARN cannot read the state cause=router answered 502: <html>"
		refusedLine = "connection refused"
		ownLine     = "WARN cannot read the state area=c cause=ShowX: the answer is no list"
		over        = "INFO the router answers state queries again"
		ownEnd      = "INFO no area fails for a cause of the router any more"
	)
	keyRefused := &vyosapi.Error{Status: 401, Message: "invalid API key"}
	restarting := fmt.Errorf("query ShowX: %w", &vyosapi.Error{Status: 502, Message: "<html>\n</html>"})
	refused := connectionRefused(t)
	own := errors.New("ShowX: the answer is no list")

	answer(keyRefused, keyRefused, keyRefused)
	check("all areas", map[string]int{keyLine: 1, over: 0})
	answer(nil, nil, keyRefused)
	check("one area stuck", map[string]int{keyLine: 1, over: 0})
	answer(restarting, nil, refused)
	check("two causes at once", map[string]int{keyLine: 1, restartLine: 1, refusedLine: 1, over: 0})
	answer(restarting, nil, own)
	check("an area's own failure", map[string]int{restartLine: 1, refusedLine: 1, ownLine: 1, over: 0})
	answer(nil, nil, own)
	check("no area with a cause of the router", map[string]int{over: 1, ownLine: 1})
	answer(nil, nil, nil)
	check("all areas read", map[string]int{over: 1, "INFO the state is read again area=c": 1})
	answer(keyRefused, keyRefused, keyRefused)
	answer(nil, nil, nil)
	check("a new fault", map[string]int{keyLine: 2, over: 2})
	check("in all", map[string]int{"WARN cannot read the state": 5, "cannot read the state area=a": 0, "cannot read the state area=b": 0, ownEnd: 0})

	// The last area with the router's cause fails for one of its own: the
	// router is not known to answer.
	answer(keyRefused, keyRefused, keyRefused)
	answer(own, own, own)
	check("an end without a read", map[string]int{keyLine: 3, over: 2, ownEnd: 1})
}
