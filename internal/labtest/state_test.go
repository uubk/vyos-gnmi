package labtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
)

const (
	// A second lab router, whose eth1 is on the segment of the first one's.
	env2URL = "VYOS_LAB2_URL"
	env2Key = "VYOS_LAB2_KEY"
	// The names and eth1 addresses the lab routers are set up with.
	lab2Name     = "lab2"
	lab1Address  = "10.99.0.1"
	lab2Address  = "10.99.0.2"
	spareOper    = "/interfaces-oper/interface[name=eth1]"
	spareDisable = spare + "/disable"
)

// getState returns the state at the path, "" while there is none.
func (l *lab) getState(t *testing.T, path string) string {
	t.Helper()
	resp, err := l.client.Get(t.Context(), &gpb.GetRequest{Type: gpb.GetRequest_STATE, Path: []*gpb.Path{gnmitest.Path(path)}})
	switch status.Code(err) {
	case codes.OK:
		return gnmitest.Value(resp.Notification[0].Update[0].Val)
	case codes.NotFound, codes.Unavailable:
		return ""
	}
	t.Fatalf("Get %s: %v", path, err)
	return ""
}

// awaitState waits until the path holds state and returns it.
func (l *lab) awaitState(t *testing.T, path string, within time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if got := l.getState(t, path); got != "" {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("no state at %s within %v\n%s", path, within, l.log.String())
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestLabInterfaces(t *testing.T) {
	l := start(t)
	caps, err := l.client.Capabilities(t.Context(), &gpb.CapabilityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var models []string
	for _, m := range caps.SupportedModels {
		models = append(models, m.Name)
	}
	if got, want := strings.Join(models, " "), "vyos vyos-interfaces-oper vyos-neighbors-oper vyos-lldp-oper vyos-routes-oper vyos-bgp-oper vyos-system-oper vyos-ipsec-oper vyos-dhcp-oper vyos-bgp-table-oper vyos-wireguard-oper vyos-gnmi-gateway vyos-gnmi-gateway-oper"; got != want {
		t.Errorf("models: %s, want %s", got, want)
	}
	for _, name := range []string{"eth0", "eth1"} {
		entry := "/interfaces-oper/interface[name=" + name + "]"
		if got := l.awaitState(t, entry+"/oper-state", 30*time.Second); got != `"up"` {
			t.Errorf("%s oper-state = %s", name, got)
		}
		var counters map[string]json.Number
		dec := json.NewDecoder(strings.NewReader(l.getState(t, entry+"/counters")))
		dec.UseNumber()
		if err := dec.Decode(&counters); err != nil || len(counters) != 8 {
			t.Errorf("%s counters: %v %v", name, counters, err)
		}
	}
	if got := l.getState(t, "/interfaces-oper/interface[name=eth0]/counters/rx-packets"); got == "" || got == "0" {
		t.Errorf("eth0 rx-packets = %q", got)
	}
	// The root holds the configuration and the state.
	resp, err := l.client.Get(t.Context(), &gpb.GetRequest{Encoding: gpb.Encoding_JSON_IETF})
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(gnmitest.Value(resp.Notification[0].Update[0].Val)), &root); err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{"vyos:vyos", "vyos-interfaces-oper:interfaces-oper"} {
		if root[member] == nil {
			t.Errorf("the root has no member %s", member)
		}
	}
	if log := l.log.String(); strings.Contains(log, "do not fit the model") {
		t.Errorf("values were left out:\n%s", log)
	}
}

func TestLabInterfaceDown(t *testing.T) {
	l := start(t)
	path := spareOper + "/oper-state"
	if got := l.awaitState(t, path, 30*time.Second); got != `"up"` {
		t.Fatalf("oper-state = %s before the test", got)
	}
	stream, err := l.client.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Mode:         gpb.SubscriptionList_STREAM,
		UpdatesOnly:  true,
		Subscription: []*gpb.Subscription{{Path: gnmitest.Path(path), Mode: gpb.SubscriptionMode_ON_CHANGE}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	values := make(chan string, 16)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) && status.Code(err) != codes.Canceled {
					values <- err.Error()
				}
				return
			}
			for _, u := range resp.GetUpdate().GetUpdate() {
				values <- gnmitest.Value(u.GetVal())
			}
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case v := <-values:
			return v
		case <-time.After(30 * time.Second):
			t.Fatalf("no update within 30s\n%s", l.log.String())
			return ""
		}
	}
	if err := l.update(t, spareDisable, `[null]`); err != nil {
		t.Fatal(err)
	}
	enabled := false
	// Also when the test fails in between.
	defer func() {
		if !enabled {
			l.delete(t, spareDisable)
		}
	}()
	if got := next(); got == `"up"` || !strings.HasPrefix(got, `"`) {
		t.Errorf("after disable: %s", got)
	}
	l.delete(t, spareDisable)
	enabled = true
	if got := next(); got != `"up"` {
		t.Errorf("after enable: %s", got)
	}
}

// lab2 returns the URL and key of the second lab router.
func lab2(t *testing.T) (url, key string) {
	t.Helper()
	url, key = os.Getenv(env2URL), os.Getenv(env2Key)
	if url == "" || key == "" {
		t.Skipf("%s and %s are not set", env2URL, env2Key)
	}
	return url, key
}

func TestLabLLDP(t *testing.T) {
	lab2(t)
	l := start(t)
	neighbour := "/lldp-oper/interface[name=eth1]/neighbor[name=" + lab2Name + "]"
	if got := l.awaitState(t, neighbour+"/port-descr", 90*time.Second); got != `"eth1"` {
		t.Errorf("port-descr of %s = %s", lab2Name, got)
	}
	if got := l.getState(t, neighbour+"/capability[type=Router]/enabled"); got != `true` {
		t.Errorf("Router capability of %s = %s", lab2Name, got)
	}
}

// ping makes the router at url ping host, through its REST API.
func ping(t *testing.T, url, key, host string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for field, value := range map[string]string{"data": `{"op":"ping","host":"` + host + `","count":3}`, "key": key} {
		if err := form.WriteField(field, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, strings.TrimRight(url, "/")+"/ping", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := Client(time.Minute).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(answer), "bytes from") {
		t.Fatalf("ping %s: %v, status %d: %s", host, err, resp.StatusCode, answer)
	}
}

func TestLabNeighbors(t *testing.T) {
	url, key := lab2(t)
	l := start(t)
	// The second router talks to the first, which then knows it.
	ping(t, url, key, lab1Address)
	neighbour := "/neighbors-oper/interface[name=eth1]/neighbor[address=" + lab2Address + "]"
	lladdr := l.awaitState(t, neighbour+"/lladdr", 30*time.Second)
	if len(lladdr) != len(`"52:54:00:00:00:00"`) {
		t.Errorf("lladdr = %s", lladdr)
	}
	if got := l.getState(t, neighbour+"/family"); got != `"inet"` {
		t.Errorf("family = %s", got)
	}
	if got := l.getState(t, neighbour+"/state"); !strings.HasPrefix(got, `["`) {
		t.Errorf("state = %s", got)
	}
}
