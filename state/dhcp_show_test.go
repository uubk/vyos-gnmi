package state

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/internal/statetest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// The made-up tables of the show commands.
const (
	leaseTable  = statetest.DHCPLeaseTable
	leaseTable6 = statetest.DHCPLeaseTable6
)

// broken is what the lease query answers when it has a lease.
var broken = &vyosapi.Error{Status: http.StatusInternalServerError, Message: "TypeError: Object of type timedelta is not JSON serializable"}

// brokenStub is a router whose lease queries fail and whose show commands
// print the tables.
func brokenStub(table, table6 string) *stubQuerier {
	return dhcpStub().
		fail(queryLeasesDhcp, dhcpInet+leaseArgs, broken).
		fail(queryLeasesDhcp, dhcpInet6+leaseArgs, broken).
		shows(leaseShow["inet"], table).
		shows(leaseShow["inet6"], table6)
}

func TestSpan(t *testing.T) {
	for text, want := range map[string]int64{
		"0:00:00": 0, "23:17:25": 83845, "1:54:56": 6896, "1 day, 0:00:10": 86410, "12 days, 1:02:03": 12*86400 + 3723,
		"100:00:00": 360000,
	} {
		if got, ok := span(text); !ok || got != want {
			t.Errorf("%q: %d %v, want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "-", "soon", "1:2", "1:60:00", "1:00:60", "-1:00:00", "1 week, 0:00:00", "1 day 0:00:00", "1:00:00 "} {
		if got, ok := span(text); ok {
			t.Errorf("%q: %d, want none", text, got)
		}
	}
}

func TestDHCPLeasesShown(t *testing.T) {
	q := brokenStub(leaseTable, leaseTable6)
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	num := func(n int64) string { return strconv.FormatInt(n, 10) }
	const hour, day = 3600, 86400
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "leases-omitted"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "state"), `"active"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "pool"), `"LAN"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "origin"), `"local"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "hostname"), `"host-a"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "mac"), `"00:00:5e:00:53:10"`},
		// The end is the remaining time from now, the start as long before
		// it as the table's two times are apart.
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "end"), num(systemStart + 23*hour)},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "start"), num(systemStart + 23*hour - day)},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "end"), num(systemStart + day + 10)},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "start"), num(systemStart + day + 10 - 2*day)},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "mac"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.20", "hostname"), ``},
		// The table has no domain.
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "domain"), ``},
		{statePath(dhcpSchema, "family=inet6", "leases-omitted"), ``},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "type"), `"IA_NA"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "duid"), `"00:04:00:00:00:00:00:00:40:00:80:00:00:00:00:00:00:02"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "end"), num(systemStart + 90*60)},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "last-communication"), num(systemStart + 90*60 - 2*hour)},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "start"), ``},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "mac"), ``},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8:100::/56", "type"), `"IA_PD"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8:100::/56", "hostname"), `"cpe"`},
		{statePath(dhcpSchema, "family=inet", "pool=LAN", "leases"), `2`},
	})
	if notes := dhcp(Options{}).Notes(tree); len(notes) > 0 {
		t.Errorf("notes %q", notes)
	}
	if strings.Contains(plain(tree), "emaining") {
		t.Errorf("the tree holds the remaining time: %s", plain(tree))
	}
}

// The lease query that works is the one asked: no show command.
func TestDHCPLeasesNotShown(t *testing.T) {
	q := dhcpStub()
	readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	if i := slices.IndexFunc(q.calls, func(c string) bool { return strings.HasPrefix(c, "show ") }); i >= 0 {
		t.Errorf("asked %q", q.calls[i])
	}
	// One family's query fails: the show command of that one alone.
	q = dhcpStub().fail(queryLeasesDhcp, dhcpInet6+leaseArgs, broken).shows(leaseShow["inet6"], leaseTable6)
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), q, nil)
	var shows []string
	for _, c := range q.calls {
		if strings.HasPrefix(c, "show ") {
			shows = append(shows, c)
		}
	}
	if want := []string{"show dhcpv6 server leases"}; !slices.Equal(shows, want) {
		t.Errorf("show commands %q, want %q", shows, want)
	}
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "domain"), `"example.net"`},
		{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "type"), `"IA_NA"`},
	})
}

func TestDHCPLeasesShownStable(t *testing.T) {
	remaining := func(text string) *stubQuerier {
		return brokenStub(strings.Replace(leaseTable, "23:00:00", text, 1), leaseTable6)
	}
	times := func(tree *data.Node) [2]string {
		return [2]string{value(t, tree, statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "start")...), value(t, tree, statePath(dhcpSchema, "family=inet", "lease=192.0.2.100", "end")...)}
	}
	first := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), remaining("23:00:00"), nil)
	began := times(first)
	// Three seconds later the router's remaining time may be off by one.
	for _, text := range []string{"22:59:57", "22:59:56", "22:59:58"} {
		next := readArea(t, dhcp(Options{clock: fixedClock(systemStart + 3)}), remaining(text), first)
		if got := times(next); got != began {
			t.Errorf("%s three seconds later: times %v, were %v", text, got, began)
		}
	}
	// The lease is renewed.
	next := readArea(t, dhcp(Options{clock: fixedClock(systemStart + 3)}), remaining("23:59:59"), first)
	if got, want := times(next), [2]string{strconv.Itoa(systemStart + 3 + 86399 - 86400), strconv.Itoa(systemStart + 3 + 86399)}; got != want {
		t.Errorf("renewed: times %v, want %v", got, want)
	}
}

func TestDHCPLeasesShownOdd(t *testing.T) {
	rows := "192.0.2.1     00:00:5e:00:53:01  active   2026-11-28 15:00:00  -                    soon            LAN     a           local\n" +
		"192.0.2.2     00:00:5e:00:53:02  active   yesterday            2026-11-29 15:00:00  1:00:00         LAN     b           local\n" +
		"192.0.2.3     00:00:5e:00:53:03  active   2026-11-29 15:00:00  2026-11-28 15:00:00  1:00:00         LAN     c           local\n" +
		"              00:00:5e:00:53:04  active   2026-11-28 15:00:00  2026-11-29 15:00:00  1:00:00         LAN     d           local\n" +
		"192.0.2.2     00:00:5e:00:53:05  active   2026-11-28 15:00:00  2026-11-29 15:00:00  1:00:00         LAN     e           local\n"
	header := leaseTable[:strings.Index(leaseTable, "192.0.2.100")]
	want := []string{
		"family inet lease 192.0.2.1 end",
		"family inet lease 192.0.2.2 start",
		"family inet lease 192.0.2.3 start",
		"family inet lease without ip",
		"family inet lease 192.0.2.2 (again)",
	}
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), brokenStub(header+rows, leaseTable6), nil, want...)
	end := strconv.Itoa(systemStart + 3600)
	checkValues(t, tree, []leafWant{
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.1", "mac"), `"00:00:5e:00:53:01"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.1", "end"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.1", "start"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.2", "end"), end},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.2", "start"), ``},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.2", "hostname"), `"b"`},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.3", "end"), end},
		{statePath(dhcpSchema, "family=inet", "lease=192.0.2.3", "start"), ``},
	})
}

func TestDHCPLeasesShownFails(t *testing.T) {
	refused := &vyosapi.Error{Status: http.StatusBadRequest, Message: "Invalid command: show [dhcp]"}
	const note = "the router fails to list the DHCP leases of family inet"
	for _, c := range []struct {
		name string
		q    *stubQuerier
	}{
		{"the command is refused", brokenStub(leaseTable, leaseTable6).failShow(leaseShow["inet"], refused)},
		{"the text is no table", brokenStub("Something else\n", leaseTable6)},
		{"the table has no address column", brokenStub(strings.Replace(leaseTable, "IP Address", "Client    ", 1), leaseTable6)},
	} {
		tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), c.q, nil)
		checkValues(t, tree, []leafWant{
			{statePath(dhcpSchema, "family=inet", "leases-omitted"), `true`},
			{statePath(dhcpSchema, "family=inet", "lease"), ``},
			{statePath(dhcpSchema, "family=inet", "pool=LAN", "leases"), `2`},
			{statePath(dhcpSchema, "family=inet6", "lease=2001:db8::100", "type"), `"IA_NA"`},
		})
		if got := dhcp(Options{}).Notes(tree); !slices.Equal(got, []string{note}) {
			t.Errorf("%s: notes %q", c.name, got)
		}
	}
	// The router does not answer, or answers with a fault of its own: the
	// read fails.
	for _, err := range []error{errors.New("router down"), &vyosapi.Error{Status: http.StatusBadGateway, Message: "502 Bad Gateway"}} {
		q := brokenStub(leaseTable, leaseTable6).failShow(leaseShow["inet"], err)
		if _, _, got := dhcp(Options{}).Read(context.Background(), q, nil); got == nil {
			t.Errorf("no error with the router answering %v", err)
		}
	}
	// A table without rows is a server without leases.
	tree := readArea(t, dhcp(Options{clock: fixedClock(systemStart)}), brokenStub(leaseTable[:strings.Index(leaseTable, "192.0.2.100")], leaseTable6), nil)
	checkValues(t, tree, []leafWant{{statePath(dhcpSchema, "family=inet", "leases-omitted"), ``}, {statePath(dhcpSchema, "family=inet", "lease"), ``}})
}
