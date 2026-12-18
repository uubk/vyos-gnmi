package state

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// systemStart is the fixed clock of the tests.
const systemStart = 1795900000

func fixedClock(seconds int64) func() time.Time {
	return func() time.Time { return time.Unix(seconds, 0) }
}

// systemStub answers the five queries with the made-up answers.
func systemStub() *stubQuerier {
	return (&stubQuerier{}).
		set(queryVersion, "", statetest.SystemVersion).
		set(queryUptime, "", statetest.SystemUptime).
		set(querySummaryCPU, "", statetest.SystemCPU).
		set(queryMemory, "", statetest.SystemMemory).
		set(queryStorage, "", statetest.SystemStorage)
}

func TestSystemLab(t *testing.T) {
	q := &stubQuerier{}
	for query, file := range map[string]string{
		queryVersion: "system-version.json", queryUptime: "system-uptime.json", querySummaryCPU: "system-cpu.json",
		queryMemory: "system-memory.json", queryStorage: "system-storage.json",
	} {
		q.set(query, "", recorded(t, file, query))
	}
	tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), q, nil)
	golden(t, tree, "system.gnmi.json")
}

func TestSystem(t *testing.T) {
	tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), systemStub(), nil)
	for _, c := range []struct {
		path []data.Elem
		want string
	}{
		{statePath(systemSchema, "version", "version"), `"2026.11.26-0016-rolling"`},
		{statePath(systemSchema, "version", "built-by"), `"builder@example.net"`},
		{statePath(systemSchema, "version", "secure-boot-detail"), `"enabled"`},
		// An empty string is no leaf, a URL is not in the model.
		{statePath(systemSchema, "version", "build-git"), ``},
		{statePath(systemSchema, "version", "hardware-serial"), ``},
		// 1d 2h 3m 4s before the clock.
		{statePath(systemSchema, "boot-time"), strconv.Itoa(systemStart - 93784)},
		{statePath(systemSchema, "load-average", "one"), `0.11`},
		{statePath(systemSchema, "load-average", "five"), `1.5`},
		{statePath(systemSchema, "load-average", "fifteen"), `0`},
		{statePath(systemSchema, "cpu", "count"), `4`},
		{statePath(systemSchema, "cpu", "model"), `["CPU A","CPU B"]`},
		{statePath(systemSchema, "memory", "total"), `18446744073709551615`},
		{statePath(systemSchema, "memory", "cached"), `5`},
		{statePath(systemSchema, "storage", "filesystem"), `"/dev/sda3"`},
		{statePath(systemSchema, "storage", "size"), `8000000000`},
		{statePath(systemSchema, "storage", "use-percentage"), `10`},
	} {
		if got := value(t, tree, c.path...); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
}

func TestSystemUptime(t *testing.T) {
	const minute, hour, day, week = 60, 3600, 86400, 7 * 86400
	// A year of seconds_to_human is 365.25 days.
	const year = 31557600
	for _, c := range []struct {
		text    string
		seconds int64
	}{
		{"5h 40m 28s", 5*hour + 40*minute + 28},
		{"0s", 0},
		{"28s", 28},
		{"7m 30s", 7*minute + 30},
		{"1m", minute},
		{"1d", day},
		{"1d 5s", day + 5},
		{"2w 3d 4h 5m 6s", 2*week + 3*day + 4*hour + 5*minute + 6},
		{"1y 51w 6d 23h 59m 59s", year + 51*week + 6*day + 23*hour + 59*minute + 59},
		{"3y", 3 * year},
	} {
		q := systemStub().set(queryUptime, "", `{"uptime":"`+c.text+`","load_average":{}}`)
		tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), q, nil)
		if got, want := value(t, tree, statePath(systemSchema, "boot-time")...), strconv.FormatInt(systemStart-c.seconds, 10); got != want {
			t.Errorf("%q: boot-time %s, want %s", c.text, got, want)
		}
		if got, want := value(t, tree, statePath(systemSchema, "uptime-seconds")...), strconv.FormatInt(c.seconds, 10); got != want {
			t.Errorf("%q: uptime-seconds %s, want %s", c.text, got, want)
		}
	}
	for _, text := range []string{"", "soon", "5x", "5", "h", "1h 1h", "1m 1h", "-5s", "1h  5s", "5s "} {
		q := systemStub().set(queryUptime, "", `{"uptime":"`+text+`","load_average":{"1":0.5}}`)
		tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), q, nil, `uptime "`+text+`"`)
		for _, name := range []string{"boot-time", "uptime-seconds"} {
			if got := value(t, tree, statePath(systemSchema, name)...); got != "" {
				t.Errorf("%q: %s %s", text, name, got)
			}
		}
		if got := value(t, tree, statePath(systemSchema, "load-average", "one")...); got != "0.5" {
			t.Errorf("%q: load %s", text, got)
		}
	}
	// No text at all.
	readArea(t, system(Options{clock: fixedClock(systemStart)}), systemStub().set(queryUptime, "", `{"uptime":7}`), nil, `uptime "7"`)
}

func TestSystemBootTimeStable(t *testing.T) {
	uptime := func(text string) *stubQuerier {
		return systemStub().set(queryUptime, "", `{"uptime":"`+text+`","load_average":{}}`)
	}
	first := readArea(t, system(Options{clock: fixedClock(systemStart)}), uptime("1m 40s"), nil)
	boot := value(t, first, statePath(systemSchema, "boot-time")...)
	// A second later the router's uptime may not have moved, or by two.
	for _, text := range []string{"1m 40s", "1m 41s", "1m 42s"} {
		next := readArea(t, system(Options{clock: fixedClock(systemStart + 1)}), uptime(text), first)
		if got := value(t, next, statePath(systemSchema, "boot-time")...); got != boot {
			t.Errorf("%s a second later: boot-time %s, was %s", text, got, boot)
		}
	}
	rebooted := readArea(t, system(Options{clock: fixedClock(systemStart + 60)}), uptime("20s"), first)
	if got, want := value(t, rebooted, statePath(systemSchema, "boot-time")...), strconv.Itoa(systemStart+40); got != want {
		t.Errorf("after a reboot: boot-time %s, want %s", got, want)
	}
}

func TestSystemStorageUnavailable(t *testing.T) {
	q := systemStub().fail(queryStorage, "", &vyosapi.QueryError{Query: queryStorage, Name: "DataUnavailable", Message: "live system"})
	tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), q, nil)
	if got := value(t, tree, statePath(systemSchema, "storage")...); got != "" {
		t.Errorf("storage = %s", got)
	}
	if got := value(t, tree, statePath(systemSchema, "memory", "cached")...); got != "5" {
		t.Errorf("memory/cached = %s", got)
	}
}

func TestSystemFails(t *testing.T) {
	down := errors.New("router down")
	unavailable := &vyosapi.QueryError{Query: "x", Name: "DataUnavailable", Message: "no"}
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"version", systemStub().fail(queryVersion, "", unavailable)},
		{"uptime", systemStub().fail(queryUptime, "", unavailable)},
		{"cpu", systemStub().fail(querySummaryCPU, "", unavailable)},
		{"memory", systemStub().fail(queryMemory, "", unavailable)},
		{"storage, the router down", systemStub().fail(queryStorage, "", down)},
		{"version is no object", systemStub().set(queryVersion, "", `[]`)},
		{"memory is no object", systemStub().set(queryMemory, "", `7`)},
	} {
		if _, _, err := system(Options{}).Read(context.Background(), c.q, nil); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
}

func TestSystemOdd(t *testing.T) {
	q := systemStub().
		set(queryMemory, "", `{"total":"12","free":-1,"used":1.5,"buffers":"many","cached":null}`).
		set(queryUptime, "", `{"uptime":"5s","load_average":{"1":"0.5","5":"high","15":true}}`).
		set(querySummaryCPU, "", `{"count":"two","models":"CPU A"}`).
		set(queryStorage, "", `{"filesystem":"/dev/sda3","use_percentage":"10%"}`)
	tree := readArea(t, system(Options{clock: fixedClock(systemStart)}), q, nil,
		"cpu count", "load-average fifteen", "load-average five", "memory buffers", "memory free", "memory used", "storage use-percentage")
	for _, c := range []struct {
		path []data.Elem
		want string
	}{
		{statePath(systemSchema, "memory", "total"), `12`},
		{statePath(systemSchema, "memory", "cached"), ``},
		{statePath(systemSchema, "load-average", "one"), `0.5`},
		{statePath(systemSchema, "cpu", "model"), `["CPU A"]`},
		{statePath(systemSchema, "storage", "filesystem"), `"/dev/sda3"`},
	} {
		if got := value(t, tree, c.path...); got != c.want {
			t.Errorf("%v = %s, want %s", c.path, got, c.want)
		}
	}
	// A load that is no object.
	readArea(t, system(Options{clock: fixedClock(systemStart)}), systemStub().set(queryUptime, "", `{"uptime":"5s","load_average":[1]}`), nil, "load-average")
}

func TestOptionsNow(t *testing.T) {
	if got := (Options{clock: fixedClock(7)}).now(); got.Unix() != 7 {
		t.Errorf("now = %v", got)
	}
	if got := (Options{}).now(); time.Since(got) > time.Minute {
		t.Errorf("now without a clock = %v", got)
	}
}
