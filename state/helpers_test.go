package state

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// stubQuerier answers queries and show commands from a table.
type stubQuerier struct {
	mu      sync.Mutex
	results map[string]string
	errs    map[string]error
	calls   []string
}

func call(name, args string) string { return name + "(" + args + ")" }

// showCall is what the stub knows a show command by.
func showCall(path []string) string { return "show " + strings.Join(path, " ") }

func (q *stubQuerier) set(name, args, result string) *stubQuerier {
	return q.answer(call(name, args), result, nil)
}

func (q *stubQuerier) fail(name, args string, err error) *stubQuerier {
	return q.answer(call(name, args), "", err)
}

// shows makes the show command answer the text.
func (q *stubQuerier) shows(path []string, text string) *stubQuerier {
	return q.answer(showCall(path), text, nil)
}

func (q *stubQuerier) failShow(path []string, err error) *stubQuerier {
	return q.answer(showCall(path), "", err)
}

// answer makes the call c answer text, or fail with err when it is set.
func (q *stubQuerier) answer(c, text string, err error) *stubQuerier {
	if err != nil {
		if q.errs == nil {
			q.errs = map[string]error{}
		}
		q.errs[c] = err
		return q
	}
	if q.results == nil {
		q.results = map[string]string{}
	}
	q.results[c] = text
	return q
}

// reply records the call c and returns its answer.
func (q *stubQuerier) reply(c string) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls = append(q.calls, c)
	if err := q.errs[c]; err != nil {
		return "", err
	}
	text, ok := q.results[c]
	if !ok {
		return "", fmt.Errorf("the stub has no answer for %s", c)
	}
	return text, nil
}

func (q *stubQuerier) Query(_ context.Context, name, args string) (json.RawMessage, error) {
	result, err := q.reply(call(name, args))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(result), nil
}

func (q *stubQuerier) QueryGroup(ctx context.Context, required []string, optional string) (map[string]json.RawMessage, error) {
	results := map[string]json.RawMessage{}
	for _, name := range required {
		raw, err := q.Query(ctx, name, "")
		if err != nil {
			return nil, err
		}
		results[name] = raw
	}
	if raw, err := q.Query(ctx, optional, ""); err == nil {
		results[optional] = raw
	}
	return results, nil
}

func (q *stubQuerier) Show(_ context.Context, path []string) (string, error) {
	return q.reply(showCall(path))
}

// shown returns the text in the answer of a show command recorded from a
// lab router.
func shown(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/lab/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Data == "" {
		t.Fatalf("%s holds no text: %v", file, err)
	}
	return answer.Data
}

// recorded returns the result in an answer recorded from a lab router.
func recorded(t testing.TB, file, query string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/lab/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Data map[string]struct {
			Data struct {
				Result json.RawMessage `json:"result"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	result := answer.Data[query].Data.Result
	if result == nil {
		t.Fatalf("%s holds no result of %s", file, query)
	}
	return string(result)
}

// plain renders the tree as plain gNMI JSON.
func plain(tree *data.Node) string { return string(data.RootJSON(tree, false)) }

// golden compares the tree, as indented JSON, with a file.
func golden(t *testing.T, tree *data.Node, file string) {
	t.Helper()
	var got bytes.Buffer
	if err := json.Indent(&got, data.RootJSON(tree, false), "", " "); err != nil {
		t.Fatal(err)
	}
	got.WriteByte('\n')
	want, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("differs from testdata/%s:\n%s", file, got.String())
	}
}

// logRecorder keeps log records as "LEVEL message key=value …", the
// logger's own attributes first.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *logRecorder) WithAttrs(attrs []slog.Attr) slog.Handler { return &withAttrs{r, attrs} }
func (r *logRecorder) WithGroup(string) slog.Handler            { return r }
func (r *logRecorder) Handle(_ context.Context, rec slog.Record) error {
	r.record(rec, nil)
	return nil
}

func (r *logRecorder) record(rec slog.Record, own []slog.Attr) {
	line := rec.Level.String() + " " + rec.Message
	for _, a := range own {
		line += " " + a.Key + "=" + a.Value.String()
	}
	rec.Attrs(func(a slog.Attr) bool {
		line += " " + a.Key + "=" + a.Value.String()
		return true
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
}

type withAttrs struct {
	*logRecorder
	attrs []slog.Attr
}

func (w *withAttrs) Handle(_ context.Context, rec slog.Record) error {
	w.record(rec, w.attrs)
	return nil
}

// count returns how many records hold the text.
func (r *logRecorder) count(text string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, l := range r.lines {
		if strings.Contains(l, text) {
			n++
		}
	}
	return n
}

func (r *logRecorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.lines, "\n")
}

// readArea reads the area with prev as the tree before, and fails the test
// on an error and on skipped values other than want, in any order.
func readArea(t testing.TB, a Area, q Querier, prev *data.Node, want ...string) *data.Node {
	t.Helper()
	tree, skipped, err := a.Read(context.Background(), q, prev)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(slices.Values(skipped)), slices.Sorted(slices.Values(want))) {
		t.Errorf("skipped\n got %q\nwant %q", skipped, want)
	}
	return tree
}

// statePath is a path in the module s: rest names list entries as
// "list=key", with the key leaf the module gives the list, and anything
// else as it is. Whether the path exists is left to data.Resolve; only a
// list the module lacks has no key to give.
func statePath(s *schema.Schema, rest ...string) []data.Elem {
	p := []data.Elem{{Name: s.Root.Name}}
	n := s.Root
	for _, r := range rest {
		name, key, isEntry := strings.Cut(r, "=")
		if n != nil {
			n = n.Child(name)
		}
		e := data.Elem{Name: name}
		if isEntry {
			if n == nil || n.Kind != schema.List {
				panic(fmt.Sprintf("%s has no list %s in %q", s.Module, name, rest))
			}
			e.Keys = map[string]string{n.Keys[0]: key}
		}
		p = append(p, e)
	}
	return p
}

// leafWant is the JSON a path of a tree holds, "" for none.
type leafWant struct {
	path []data.Elem
	want string
}

func checkValues(t *testing.T, tree *data.Node, cases []leafWant) {
	t.Helper()
	for _, c := range cases {
		if got := value(t, tree, c.path...); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
}
