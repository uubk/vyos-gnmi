package labtest

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

// What the lab routers are set up with for IPsec and DHCP.
const (
	// The tunnel between the two routers, the name its SA has in the
	// router's API, and an address behind it on each side.
	tunnelPeer    = "LAB2"
	tunnelSA      = "lab2"
	tunnelLocal   = "10.99.111.1"
	tunnelConn    = "/ipsec-oper/connection[name=" + tunnelPeer + "]"
	tunnelDisable = "/vyos/vpn/ipsec/site-to-site/peer[name=" + tunnelPeer + "]/disable"
	// A connection whose peer does not exist.
	deadConn = "/ipsec-oper/connection[name=DEAD]"
	// The DHCP pools on eth1 vif 10, where lab2 is a client.
	dhcpInet    = "/dhcp-oper/family[name=inet]"
	dhcpInet6   = "/dhcp-oper/family[name=inet6]"
	dhcpPool    = "LAB"
	dhcpPool6   = "LAB6"
	dhcpMapping = "/static-mapping[name=printer]"
	lab2MAC     = "52:54:00:02:00:01"
	lab2Lease   = "10.99.10.100"
)

// number reads the state at the path as a number.
func (l *lab) number(t *testing.T, path string) int64 {
	t.Helper()
	text := l.awaitState(t, path, 30*time.Second)
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		t.Fatalf("%s = %s, want a number", path, text)
	}
	return n
}

func (l *lab) noMisfit(t *testing.T) {
	t.Helper()
	if log := l.log.String(); strings.Contains(log, "do not fit the model") {
		t.Errorf("log:\n%s", log)
	}
}

func TestLabSystem(t *testing.T) {
	l := start(t)
	if got, want := l.awaitState(t, "/system-oper/version/version", 30*time.Second), `"`+vyos.Pinned().Pin.Version+`"`; got != want {
		t.Errorf("version = %s, want %s", got, want)
	}
	if got := l.number(t, "/system-oper/memory/total"); got <= 0 {
		t.Errorf("memory/total = %d", got)
	}
	if got := l.number(t, "/system-oper/cpu/count"); got <= 0 {
		t.Errorf("cpu/count = %d", got)
	}
	boot := l.number(t, "/system-oper/boot-time")
	if now := time.Now().Unix(); boot >= now || boot < now-365*86400 {
		t.Errorf("boot-time = %d, now is %d", boot, now)
	}
	// Several polls later.
	time.Sleep(15 * time.Second)
	if got := l.number(t, "/system-oper/boot-time"); got != boot {
		t.Errorf("boot-time = %d, was %d", got, boot)
	}
	l.noMisfit(t)
}

// tunnelPackets returns the packets received by the child SAs of the
// tunnel's established SA, and whether there is such an SA.
func (l *lab) tunnelPackets(t *testing.T) (packets int64, ok bool) {
	t.Helper()
	var sas []struct {
		Name    string `json:"name"`
		State   string `json:"state"`
		ChildSA []struct {
			Counters struct {
				PacketsIn int64 `json:"packets-in"`
			} `json:"counters"`
		} `json:"child-sa"`
	}
	text := l.getState(t, "/ipsec-oper/sa")
	if text == "" {
		return 0, false
	}
	if err := json.Unmarshal([]byte(text), &sas); err != nil {
		t.Fatalf("/ipsec-oper/sa: %v: %s", err, text)
	}
	for _, sa := range sas {
		if sa.Name != tunnelSA || sa.State != "ESTABLISHED" || len(sa.ChildSA) == 0 {
			continue
		}
		for _, c := range sa.ChildSA {
			packets += c.Counters.PacketsIn
		}
		return packets, true
	}
	return 0, false
}

// awaitTunnel waits until the tunnel has an established SA with a child.
func (l *lab) awaitTunnel(t *testing.T) int64 {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		if packets, ok := l.tunnelPackets(t); ok {
			return packets
		}
		if time.Now().After(deadline) {
			t.Fatalf("no established SA of %s\n%s", tunnelSA, l.log.String())
		}
		time.Sleep(time.Second)
	}
}

func TestLabIPsec(t *testing.T) {
	url2, key2 := lab2(t)
	l := start(t)
	if got := l.awaitState(t, tunnelConn+"/state", 30*time.Second); got != `"up"` {
		t.Errorf("state of %s = %s", tunnelPeer, got)
	}
	if got := l.getState(t, tunnelConn+"/child[name="+tunnelPeer+"-tunnel-1]/state"); got != `"up"` {
		t.Errorf("state of the tunnel of %s = %s", tunnelPeer, got)
	}
	if got := l.awaitState(t, deadConn+"/state", 30*time.Second); got == `"up"` {
		t.Errorf("state of the connection to a dead peer = %s", got)
	}
	before := l.awaitTunnel(t)
	ping(t, url2, key2, tunnelLocal)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if after, ok := l.tunnelPackets(t); ok && after > before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("packets-in stays %d after a ping through the tunnel\n%s", before, l.log.String())
		}
		time.Sleep(time.Second)
	}
	l.noMisfit(t)
}

func TestLabIPsecDown(t *testing.T) {
	lab2(t)
	l := start(t)
	path := tunnelConn + "/state"
	if got := l.awaitState(t, path, 30*time.Second); got != `"up"` {
		t.Fatalf("state of %s = %s before the test", tunnelPeer, got)
	}
	notes := gnmitest.Watch(t, l.client, path)
	// next returns the next notification's lines about the state.
	next := func() string {
		t.Helper()
		select {
		case lines := <-notes:
			return strings.Join(lines, "\n")
		case <-time.After(60 * time.Second):
			t.Fatalf("no notification within 60s\n%s", l.log.String())
			return ""
		}
	}
	if err := l.update(t, tunnelDisable, `[null]`); err != nil {
		t.Fatal(err)
	}
	enabled := false
	// Also when the test fails in between.
	defer func() {
		if !enabled {
			l.delete(t, tunnelDisable)
		}
	}()
	// A disabled peer is no connection of the router any more, or one that
	// is down.
	if got := next(); got != "delete "+path && (strings.Contains(got, `"up"`) || !strings.HasPrefix(got, path+" ")) {
		t.Errorf("after disable: %s", got)
	}
	l.delete(t, tunnelDisable)
	enabled = true
	for got := next(); got != path+` "up"`; got = next() {
		if !strings.HasPrefix(got, path+" ") {
			t.Errorf("after enable: %s", got)
		}
	}
	// The tunnel carries traffic again before the next test.
	l.awaitTunnel(t)
}

func TestLabDHCP(t *testing.T) {
	lab2(t)
	l := start(t)
	if got := l.number(t, dhcpInet+"/pool[name="+dhcpPool+"]/leases"); got < 1 {
		t.Errorf("leases of %s = %d, want lab2's", dhcpPool, got)
	}
	if got := l.number(t, dhcpInet6+"/pool[name="+dhcpPool6+"]/leases"); got < 1 {
		t.Errorf("leases of %s = %d, want lab2's", dhcpPool6, got)
	}
	if got := l.getState(t, dhcpInet+dhcpMapping+"/ip"); got != `"10.99.10.50"` {
		t.Errorf("ip of the static mapping = %s", got)
	}
	if got := l.getState(t, dhcpInet6+dhcpMapping+"/ip-addresses"); got != `["fd00:99:10::50"]` {
		t.Errorf("ip-addresses of the static mapping = %s", got)
	}
	// lab2's leases, whichever way the router lists them.
	lease := dhcpInet + "/lease[ip=" + lab2Lease + "]"
	if got := l.awaitState(t, lease+"/mac", 30*time.Second); got != `"`+lab2MAC+`"` {
		t.Errorf("mac of lab2's lease = %s", got)
	}
	if got := l.getState(t, lease+"/pool"); got != `"`+dhcpPool+`"` {
		t.Errorf("pool of lab2's lease = %s", got)
	}
	now := time.Now().Unix()
	if start, end := l.number(t, lease+"/start"), l.number(t, lease+"/end"); start >= now || end <= now || end-start != 86400 {
		t.Errorf("lab2's lease from %d to %d, now is %d", start, end, now)
	}
	// Several polls later.
	end := l.number(t, lease+"/end")
	time.Sleep(15 * time.Second)
	if got := l.number(t, lease+"/end"); got != end {
		t.Errorf("end of lab2's lease = %d, was %d", got, end)
	}
	if leases := l.getState(t, dhcpInet6+"/lease"); !strings.Contains(leases, `"pool":"`+dhcpPool6+`"`) || !strings.Contains(leases, `"type":"IA_NA"`) {
		t.Errorf("leases of inet6: %s", leases)
	}
	for _, family := range []string{dhcpInet, dhcpInet6} {
		if got := l.getState(t, family+"/leases-omitted"); got != "" {
			t.Errorf("%s/leases-omitted = %s", family, got)
		}
	}
	l.noMisfit(t)
}
