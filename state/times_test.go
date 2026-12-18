package state

import (
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

var timesSchema = module("times", "Test.",
	leaf("since", schema.Uint64),
	list("item", "name", "items", leaf("since", schema.Uint64)))

func timesTree(t *testing.T, doc string) *data.Node {
	t.Helper()
	tree, err := data.Build(timesSchema.Root, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestStableTime(t *testing.T) {
	const start = 1795900000
	at := func(seconds int64) time.Time { return time.Unix(start+seconds, 0) }
	top := statePath(timesSchema, "since")
	if got := stableTime(at(0), 100, nil, top...); got != start-100 {
		t.Errorf("first poll: %d, want %d", got, start-100)
	}
	prev := timesTree(t, `{"times-oper":{"since":1795899900,"item":[{"name":"a","since":"1795899000"}]}}`)
	for _, c := range []struct {
		name string
		now  time.Time
		age  int64
		path []data.Elem
		want int64
	}{
		{"the age did not move", at(1), 100, top, start - 100},
		{"the age moved with the clock", at(1), 101, top, start - 100},
		{"the age moved ahead of the clock", at(1), 102, top, start - 100},
		{"two seconds later", at(1), 99, top, start - 100},
		{"three seconds later", at(1), 98, top, start - 97},
		{"three seconds earlier", at(1), 104, top, start - 103},
		{"a reboot", at(60), 5, top, start + 55},
		{"in a list", at(1), 1001, statePath(timesSchema, "item=a", "since"), start - 1000},
		{"an entry that was not there", at(1), 1001, statePath(timesSchema, "item=b", "since"), start - 1000},
		{"a new entry with another age", at(1), 7, statePath(timesSchema, "item=b", "since"), start - 6},
	} {
		if got := stableTime(c.now, c.age, prev, c.path...); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	// A tree without the leaf, as of an area that was not configured.
	if got := stableTime(at(1), 100, data.Empty(timesSchema.Root), top...); got != start-99 {
		t.Errorf("empty tree: %d, want %d", got, start-99)
	}
}
