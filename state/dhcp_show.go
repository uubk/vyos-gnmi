package state

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// The leases as the router's op-mode command prints them, read when its
// query fails: ShowServerLeasesDhcp of VyOS 2026.11.26-0016-rolling
// answers HTTP 500 as soon as it has a lease to list, because it cannot
// write the lease's remaining time as JSON. A router whose query works is
// never asked for the text.

// leaseShow are the commands that print the leases of a family.
var leaseShow = map[string][]string{
	"inet":  {"dhcp", "server", "leases"},
	"inet6": {"dhcpv6", "server", "leases"},
}

// leaseColumns are the columns of the table by the member of a lease the
// query has for them.
var leaseColumns = map[string]string{
	"IP Address": "ip", "IPv6 address": "ip", "MAC address": "mac", "State": "state", "Pool": "pool",
	"Hostname": "hostname", "Origin": "origin", "Type": "type", "DUID": "duid",
}

// leaseBegins are the columns that say when a lease began, by its member.
var leaseBegins = map[string]string{"Lease start": "start", "Last communication": "last_communication"}

const (
	columnExpiration = "Lease expiration"
	columnRemaining  = "Remaining"
	fieldLeaseEnd    = "end"

	// tableTime is how the table writes a time, in the router's time zone
	// and without it.
	tableTime = "2006-01-02 15:04:05"
)

// A span of time as Python writes it: "23:17:25", "1 day, 0:00:10".
var spanText = regexp.MustCompile(`^(?:([0-9]+) days?, )?([0-9]+):([0-5][0-9]):([0-5][0-9])$`)

// span reads a span of time of the table, in seconds.
func span(text string) (seconds int64, ok bool) {
	m := spanText.FindStringSubmatch(text)
	if m == nil {
		return 0, false
	}
	for i, unit := range []int64{86400, 3600, 60, 1} {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.ParseInt(m[i+1], 10, 32)
		if err != nil {
			return 0, false
		}
		seconds += n * unit
	}
	return seconds, true
}

// shownLeases asks the command of the family and returns its leases with
// the members the query would give. listed is false when the router gives
// no table of leases.
func (b *builder) shownLeases(ctx context.Context, q Querier, family string, times ages, where string) (leases []object, listed bool, err error) {
	printed, err := q.Show(ctx, leaseShow[family])
	var apiErr *vyosapi.Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, ok := vyosapi.Table(printed)
	if !ok {
		return nil, false, nil
	}
	s := dhcpSchema.Root.Child("family").Child("lease")
	for _, row := range rows {
		lease := object{}
		for column, cell := range row {
			if field, ok := leaseColumns[column]; ok {
				lease[field], _ = json.Marshal(cell)
			}
		}
		if lease["ip"] == nil {
			// Another table than that of the leases.
			return nil, false, nil
		}
		if ip := text(lease["ip"]); ip != "" {
			b.leaseTimes(lease, row, times.below(s.Name, s.Keys[0], ip), where+" "+ip)
		}
		leases = append(leases, lease)
	}
	return leases, true, nil
}

// leaseTimes sets the end of the lease and when it began. The table's
// times are in the router's time zone, which it does not name: the end is
// taken from the remaining time, and the beginning lies as long before it
// as the two times of the table are apart.
func (b *builder) leaseTimes(lease object, row map[string]string, times ages, where string) {
	remaining, ok := span(row[columnRemaining])
	if !ok {
		b.skip(where + " " + fieldLeaseEnd)
		return
	}
	end := times.at(fieldLeaseEnd, -remaining)
	lease[fieldLeaseEnd] = json.RawMessage(strconv.FormatInt(end, 10))
	for column, field := range leaseBegins {
		began, has := row[column]
		if !has {
			continue
		}
		from, errFrom := time.Parse(tableTime, began)
		to, errTo := time.Parse(tableTime, row[columnExpiration])
		if errFrom != nil || errTo != nil || to.Before(from) {
			b.skip(where + " " + strings.ReplaceAll(field, "_", "-"))
			continue
		}
		lease[field] = json.RawMessage(strconv.FormatInt(end-int64(to.Sub(from)/time.Second), 10))
	}
}
