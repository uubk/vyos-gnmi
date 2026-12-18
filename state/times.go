package state

import (
	"encoding/json"
	"strconv"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

// timeJitter is how far, in seconds, a time computed from an age may move
// between two polls while it is the same time: the router's age and the
// clock here each round to a second.
const timeJitter = 2

// stableTime is the time, in seconds since the epoch, of what was age
// seconds ago at now. It is the value of the leaf at path in prev, the
// tree of the poll before, while the two differ by no more than the
// jitter: a time served does not move by a second from poll to poll.
func stableTime(now time.Time, age int64, prev *data.Node, path ...data.Elem) int64 {
	t := now.Unix() - age
	if prev == nil {
		return t
	}
	p, err := data.Resolve(prev.Schema(), path)
	if err != nil {
		return t
	}
	n, ok := data.Lookup(prev, p)
	if !ok || len(n.Values()) != 1 {
		return t
	}
	before, err := strconv.ParseInt(n.Values()[0], 10, 64)
	if err != nil || before-t > timeJitter || t-before > timeJitter {
		return t
	}
	return before
}

// ages turns the ages the router gives into times that hold from poll to
// poll. path leads to the node whose times they are.
type ages struct {
	now  time.Time
	prev *data.Node
	path []data.Elem
}

// below returns the ages of the entry of a list below a's node.
func (a ages) below(list, key, value string) ages {
	a.path = append(a.path[:len(a.path):len(a.path)], data.Elem{Name: list, Keys: map[string]string{key: value}})
	return a
}

// at is the time of the leaf below a's node of what was age seconds ago,
// as stableTime gives it.
func (a ages) at(leaf string, age int64) int64 {
	return stableTime(a.now, age, a.prev, append(a.path[:len(a.path):len(a.path)], data.Elem{Name: leaf})...)
}

// setTime sets the time leaf of e from the age raw, when the router gives one.
func (b *builder) setTime(e map[string]any, leaf string, raw json.RawMessage, a ages, where string) {
	if isNull(raw) {
		return
	}
	age, err := strconv.ParseInt(scalarText(raw), 10, 64)
	if err != nil || age < 0 {
		b.skip(where + " " + leaf)
		return
	}
	e[leaf] = json.Number(strconv.FormatInt(a.at(leaf, age), 10))
}
