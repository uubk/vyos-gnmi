package labtest

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
)

// The WireGuard tunnel the test sets up between the lab routers and
// removes again, and the made-up peers it gives the first one beside lab2.
const (
	wgName      = "wg9"
	wgPort      = 51899
	wgLab1      = "10.99.119.1"
	wgLab2      = "10.99.119.2"
	wgMadeUp    = 200
	wgConfig    = "/vyos/interfaces/wireguard[name=" + wgName + "]"
	wgOper      = "/wireguard-oper/interface[name=" + wgName + "]"
	wgLab2Peer  = wgOper + "/peer[name=" + lab2Name + "]"
	wgKeepalive = 5
)

// wgKey returns a new private key and its public key, in base64.
func wgKey(t *testing.T) (private, public string) {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(k.Bytes()), base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}

func madeUpPeer(t *testing.T, i int) map[string]any {
	t.Helper()
	_, public := wgKey(t)
	return map[string]any{"name": fmt.Sprintf("dev%03d", i), "public-key": public, "allowed-ips": []string{fmt.Sprintf("10.99.%d.%d/32", 120+i/250, 1+i%250)}}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// wgSession is what the first router serves of its peer lab2.
type wgSession struct {
	handshake, rx, tx int64
}

func (l *lab) wgSession(t *testing.T) wgSession {
	t.Helper()
	return wgSession{l.number(t, wgLab2Peer+"/latest-handshake"), l.number(t, wgLab2Peer+"/rx-bytes"), l.number(t, wgLab2Peer+"/tx-bytes")}
}

// timedChange runs the change and returns how long the Set took.
func timedChange(t *testing.T, what string, change func() error) time.Duration {
	t.Helper()
	started := time.Now()
	if err := change(); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	took := time.Since(started)
	t.Logf("%s: the Set took %v", what, took.Round(time.Millisecond))
	return took
}

// unbroken waits for two polls of WireGuard and fails when the session
// of lab2 was cut: a peer the kernel removes and adds again restarts its
// counters, and its handshake is renewed only by traffic.
func (l *lab) unbroken(t *testing.T, what string, before wgSession) wgSession {
	t.Helper()
	time.Sleep(15 * time.Second)
	after := l.wgSession(t)
	if after.rx < before.rx || after.tx < before.tx {
		t.Errorf("%s cut lab2's session: %+v before, %+v after", what, before, after)
	}
	t.Logf("%s: lab2's session %+v before, %+v after", what, before, after)
	return after
}

// A WireGuard interface with a secret private key and about 200 peers is
// written through the gateway, its peers' state is served, and adding or
// removing one peer leaves the session of another one standing.
func TestLabWireGuard(t *testing.T) {
	url2, key2 := lab2(t)
	l := start(t)
	l2 := startAt(t, url2, key2)
	private1, public1 := wgKey(t)
	private2, public2 := wgKey(t)

	peers := []map[string]any{{"name": lab2Name, "public-key": public2, "allowed-ips": []string{wgLab2 + "/32"}}}
	for i := range wgMadeUp {
		peers = append(peers, madeUpPeer(t, i))
	}
	t.Cleanup(func() { l.delete(t, wgConfig) })
	timedChange(t, fmt.Sprintf("adding %s with %d peers", wgName, len(peers)), func() error {
		return l.update(t, wgConfig, mustJSON(t, map[string]any{
			"address": []string{wgLab1 + "/24"}, "port": wgPort, "private-key": private1, "peer": peers,
		}))
	})
	t.Cleanup(func() { l2.delete(t, wgConfig) })
	if err := l2.update(t, wgConfig, mustJSON(t, map[string]any{
		"address": []string{wgLab2 + "/24"}, "private-key": private2,
		"peer": []map[string]any{{"name": "lab", "public-key": public1, "allowed-ips": []string{wgLab1 + "/32"},
			"address": lab1Address, "port": wgPort, "persistent-keepalive": wgKeepalive}},
	})); err != nil {
		t.Fatal(err)
	}

	// The private key is on the router and nowhere in what the gateway serves.
	if !strings.Contains(l.routerConfig(t), private1) {
		t.Errorf("the router does not hold the private key")
	}
	if got, err := l.get(t, wgConfig); err != nil || strings.Contains(got, private1) || strings.Contains(got, "private-key") {
		t.Errorf("Get %s = %s, %v", wgConfig, got, err)
	}

	ping(t, url2, key2, wgLab1)
	if got := l.awaitState(t, wgLab2Peer+"/endpoint-address", 60*time.Second); got != `"`+lab2Address+`"` {
		t.Errorf("endpoint-address of lab2 = %s", got)
	}
	if got := l.getState(t, wgLab2Peer+"/public-key"); got != `"`+public2+`"` {
		t.Errorf("public-key of lab2 = %s", got)
	}
	if got := l.getState(t, wgLab2Peer+"/allowed-ips"); got != `["`+wgLab2+`/32"]` {
		t.Errorf("allowed-ips of lab2 = %s", got)
	}
	if got := l.getState(t, wgOper+"/listen-port"); got != strconv.Itoa(wgPort) {
		t.Errorf("listen-port = %s", got)
	}
	session := l.wgSession(t)
	if now := time.Now().Unix(); session.handshake > now+2 || session.handshake < now-180 {
		t.Errorf("latest-handshake = %d, now is %d", session.handshake, now)
	}
	if session.rx <= 0 || session.tx <= 0 {
		t.Errorf("session %+v carried nothing", session)
	}
	first := wgOper + "/peer[name=dev000]"
	if got := l.getState(t, first+"/latest-handshake"); got != "" {
		t.Errorf("latest-handshake of a peer that never answered = %s", got)
	}
	if got := l.getState(t, first+"/rx-bytes"); got != `0` {
		t.Errorf("rx-bytes of a peer that never answered = %s", got)
	}

	started := time.Now()
	if _, err := l.api.Show(t.Context(), []string{"interfaces", "wireguard", wgName, "summary"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("the summary of %d peers took %v", len(peers), time.Since(started).Round(time.Millisecond))

	added := madeUpPeer(t, wgMadeUp)
	timedChange(t, fmt.Sprintf("adding one peer beside %d", len(peers)), func() error {
		return l.update(t, wgConfig+"/peer[name="+added["name"].(string)+"]", mustJSON(t, added))
	})
	session = l.unbroken(t, "adding a peer", session)
	if got := l.getState(t, wgOper+"/peer[name="+added["name"].(string)+"]/public-key"); got != `"`+added["public-key"].(string)+`"` {
		t.Errorf("the added peer = %s", got)
	}

	timedChange(t, fmt.Sprintf("removing one peer of %d", len(peers)+1), func() error {
		_, err := l.client.Set(t.Context(), &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path(wgConfig + "/peer[name=dev000]")}})
		return err
	})
	l.unbroken(t, "removing a peer", session)
	if got := l.getState(t, first+"/public-key"); got != "" {
		t.Errorf("the removed peer is served: %s", got)
	}
	ping(t, url2, key2, wgLab1)
	l.noMisfit(t)
}
