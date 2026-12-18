package state

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/uubk/gnxi-kit/v2/schema"
	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	queryVersion    = "ShowVersion"
	queryUptime     = "ShowUptime"
	querySummaryCPU = "ShowSummaryCpu"
	queryMemory     = "ShowMemory"
	queryStorage    = "ShowStorage"

	fieldUptime = "uptime"
	fieldLoad   = "load_average"

	leafBootTime      = "boot-time"
	leafUptimeSeconds = "uptime-seconds"
)

var systemSchema = module("system", "Build, hardware and load of a VyOS router, as it reports them.",
	container("version", leaves(schema.String,
		"version", "flavor", "built-by", "built-on", "build-uuid", "build-git", "build-branch", "build-type",
		"build-comment", "release-train", "architecture", "system-arch", "system-type", "boot-via",
		"hardware-vendor", "hardware-model", "hardware-serial", "hardware-uuid", "secure-boot", "secure-boot-detail")...),
	timeLeaf(leafBootTime, "When the router started"),
	leaf(leafUptimeSeconds, schema.Uint64),
	container("load-average", leaves(schema.Decimal, "one", "five", "fifteen")...),
	container("cpu", leaf("count", schema.Uint32), leafList("model")),
	&schema.Node{Name: "memory", Kind: schema.Container, Help: "Memory in bytes; free is MemAvailable.",
		Children: leaves(schema.Uint64, "total", "free", "used", "buffers", "cached")},
	container("storage", append(append(
		leaves(schema.String, "filesystem"),
		leaves(schema.Uint64, "size", "used", "avail")...),
		leaf("use-percentage", schema.Uint32))...))

// systemParts are the containers that are one query's answer each.
var systemParts = []struct {
	name, query string
	rename      map[string]string
	// optional is set for a query whose op-mode error leaves the container
	// out: ShowStorage of VyOS 2026.11.26-0016-rolling has none to give on
	// a live-booted system.
	optional bool
}{
	{name: "version", query: queryVersion},
	{name: "cpu", query: querySummaryCPU, rename: map[string]string{"model": "models"}},
	{name: "memory", query: queryMemory},
	{name: "storage", query: queryStorage, optional: true},
}

// loadFields are the members of the load, minutes as the router names them.
var loadFields = map[string]string{"one": "1", "five": "5", "fifteen": "15"}

func system(o Options) Area {
	return Area{
		Name: "system", Schema: systemSchema, Every: 2,
		Read: func(ctx context.Context, q Querier, prev *data.Node) (*data.Node, []string, error) {
			return readSystem(ctx, q, prev, o)
		},
	}
}

func readSystem(ctx context.Context, q Querier, prev *data.Node, o Options) (*data.Node, []string, error) {
	var b builder
	root := systemSchema.Root
	top := map[string]any{}
	for _, part := range systemParts {
		answer, err := queryObject(ctx, q, part.query, "")
		var qe *vyosapi.QueryError
		if part.optional && errors.As(err, &qe) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		b.part(top, root.Child(part.name), answer, part.rename)
	}

	answer, err := queryObject(ctx, q, queryUptime, "")
	if err != nil {
		return nil, nil, err
	}
	times := ages{now: o.now(), prev: prev, path: []data.Elem{{Name: root.Name}}}
	if seconds, ok := uptimeSeconds(text(answer[fieldUptime])); ok {
		top[leafUptimeSeconds] = json.Number(strconv.FormatInt(seconds, 10))
		top[leafBootTime] = json.Number(strconv.FormatInt(times.at(leafBootTime, seconds), 10))
	} else {
		b.skip(fieldUptime + " " + strconv.Quote(scalarText(answer[fieldUptime])))
	}
	load := root.Child("load-average")
	if averages := asObject(answer[fieldLoad]); averages != nil {
		b.part(top, load, averages, loadFields)
	} else if !isNull(answer[fieldLoad]) {
		b.skip(load.Name)
	}
	return b.tree(systemSchema, top)
}

// part sets the container s in top to the leaves src has of it.
func (b *builder) part(top map[string]any, s *schema.Node, src object, rename map[string]string) {
	members := map[string]any{}
	b.leaves(members, s, src, rename, s.Name)
	if len(members) > 0 {
		top[s.Name] = members
	}
}

// uptimeUnits are the units of the router's uptime text in its order, with
// their seconds. seconds_to_human of VyOS 2026.11.26-0016-rolling writes
// each part that is not 0 as a number and its unit, parts separated by a
// space; its year has 365.25 days.
var uptimeUnits = []struct {
	unit    byte
	seconds int64
}{{'y', 31557600}, {'w', 7 * 86400}, {'d', 86400}, {'h', 3600}, {'m', 60}, {'s', 1}}

// uptimeSeconds reads a text like "5h 40m 28s".
func uptimeSeconds(text string) (seconds int64, ok bool) {
	if text == "" {
		return 0, false
	}
	next := 0
	for _, part := range strings.Split(text, " ") {
		if len(part) < 2 {
			return 0, false
		}
		digits, unit := part[:len(part)-1], part[len(part)-1]
		n, err := strconv.ParseUint(digits, 10, 32)
		if err != nil {
			return 0, false
		}
		for next < len(uptimeUnits) && uptimeUnits[next].unit != unit {
			next++
		}
		if next == len(uptimeUnits) {
			return 0, false
		}
		seconds += int64(n) * uptimeUnits[next].seconds
		next++
	}
	return seconds, true
}
