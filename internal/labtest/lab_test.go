package labtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/testkit"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/internal/gateway"
	"github.com/uubk/vyos-gnmi/v2/internal/targettest"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	envSlow = "VYOS_LAB_SLOW"
	// spare is an interface of the lab router that nothing depends on.
	spare = "/vyos/interfaces/ethernet[name=eth1]"
	// firstRead bounds the wait for the gateway's first read of a real
	// router.
	firstRead = 30 * time.Second
)

// labTarget is the name the gateway serves a lab router by.
const labTarget = "lab"

type lab struct {
	client gpb.GNMIClient
	conn   *grpc.ClientConn
	api    *vyosapi.Client
	log    *testkit.Buffer
}

// start runs the gateway against the lab router, with the flags of more,
// and waits for its first read.
func start(t *testing.T, more ...string) *lab {
	t.Helper()
	url, key := Router(t)
	return startAt(t, url, key, more...)
}

// startAt runs the gateway against the router at url, with the flags of
// more, and waits for its first read.
func startAt(t *testing.T, url, key string, more ...string) *lab {
	t.Helper()
	g := serve(t, []targettest.Router{{Name: labTarget, URL: url, Key: key}}, more, targettest.Target(labTarget)...)
	l := &lab{client: g.Client, conn: g.Conn, api: vyosapi.New(url, key, Client(2*time.Minute)), log: g.Log}
	testkit.Within(t, firstRead, "the gateway's read of the router", func() bool {
		_, err := l.client.Get(t.Context(), &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/vyos")}})
		return err == nil
	})
	return l
}

// shared are the members of the defaults of the targets files of the lab
// tests: a guard of a minute, the configuration read again every 2 seconds,
// the state every 2.
var shared = targettest.Shared("guard", "1m", "reread", "2s", "state-poll", "2s")

// serve writes the targets file of routers, which take the members of
// shared, and runs the gateway on it.
func serve(t *testing.T, routers []targettest.Router, more []string, opts ...grpc.DialOption) *gnmitest.Running {
	t.Helper()
	secrets, settings := t.TempDir(), t.TempDir()
	targettest.WriteSettings(t, settings, secrets, shared, routers...)
	return runGateway(t, settings, secrets, more, opts...)
}

// runGateway runs the gateway on the settings and secrets, with the flags of
// more, and connects to it with opts.
func runGateway(t *testing.T, settings, secrets string, more []string, opts ...grpc.DialOption) *gnmitest.Running {
	t.Helper()
	tlsDir, creds := targettest.NewTLS(t)
	return gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		args := []string{"-tls", tlsDir, "-listen", "127.0.0.1:0", "-settings", settings, "-secrets", secrets}
		return gateway.Run(ctx, append(args, more...), log, func(a, _ net.Addr) { ready(a) })
	}, append(opts, grpc.WithTransportCredentials(creds))...)
}

func (l *lab) get(t *testing.T, path string) (string, error) {
	t.Helper()
	resp, err := l.client.Get(t.Context(), &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path(path)}})
	if err != nil {
		return "", err
	}
	return gnmitest.Value(resp.Notification[0].Update[0].Val), nil
}

func (l *lab) update(t *testing.T, path, json string) error {
	t.Helper()
	_, err := l.client.Set(t.Context(), &gpb.SetRequest{Update: []*gpb.Update{{
		Path: gnmitest.Path(path), Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(json)}},
	}}})
	return err
}

func (l *lab) delete(t *testing.T, path string) {
	t.Helper()
	if _, err := l.client.Set(t.Context(), &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path(path)}}); err != nil {
		t.Errorf("delete %s: %v", path, err)
	}
}

// routerConfig is the configuration as the router itself gives it.
func (l *lab) routerConfig(t *testing.T) string {
	t.Helper()
	raw, err := l.api.Config(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestLabGetRoot(t *testing.T) {
	l := start(t)
	got, err := l.get(t, "/")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `{"vyos":{`) || !strings.Contains(got, `"interfaces":{`) || !strings.Contains(got, `"ethernet":[{"name":"eth0"`) {
		t.Errorf("root = %s", got)
	}
	if log := l.log.String(); strings.Contains(log, "does not know") || strings.Contains(log, "the schema describes") {
		t.Errorf("the router and the schema differ:\n%s", log)
	}
}

func TestLabSetGetDelete(t *testing.T) {
	l := start(t)
	path := spare + "/description"
	text := "lab test ü #1"
	if err := l.update(t, path, `"`+text+`"`); err != nil {
		t.Fatal(err)
	}
	defer l.delete(t, path)
	if got, err := l.get(t, path); err != nil || got != `"`+text+`"` {
		t.Errorf("Get = %s, %v", got, err)
	}
	var config struct {
		Interfaces struct {
			Ethernet map[string]struct {
				Description string `json:"description"`
			} `json:"ethernet"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal([]byte(l.routerConfig(t)), &config); err != nil || config.Interfaces.Ethernet["eth1"].Description != text {
		t.Errorf("the router holds %q, %v", config.Interfaces.Ethernet["eth1"].Description, err)
	}
	l.delete(t, path)
	if _, err := l.get(t, path); status.Code(err) != codes.NotFound {
		t.Errorf("Get after delete: %v", err)
	}
}

func TestLabSubscribe(t *testing.T) {
	l := start(t)
	stream, err := l.client.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Mode:         gpb.SubscriptionList_STREAM,
		UpdatesOnly:  true,
		Subscription: []*gpb.Subscription{{Path: gnmitest.Path(spare), Mode: gpb.SubscriptionMode_ON_CHANGE}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 16)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) && status.Code(err) != codes.Canceled {
					lines <- err.Error()
				}
				return
			}
			if resp.GetSyncResponse() {
				lines <- "sync"
				continue
			}
			lines <- strings.Join(gnmitest.Lines(resp.GetUpdate()), "; ")
		}
	}()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-lines:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(60 * time.Second):
			t.Fatalf("no message, want %q", want)
		}
	}
	expect("sync")
	path := spare + "/description"
	if err := l.update(t, path, `"watched"`); err != nil {
		t.Fatal(err)
	}
	expect(path + ` "watched"`)
	l.delete(t, path)
	expect("delete " + path)
}

func TestLabRefused(t *testing.T) {
	l := start(t)
	before := l.routerConfig(t)
	err := l.update(t, spare+"/mtu", `7`)
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("mtu below the range: %v", err)
	}
	// The schema takes the value, the router refuses it.
	err = l.update(t, spare+"/description", `"a 'quoted' word"`)
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "single quote") {
		t.Errorf("value the router refuses: %v", err)
	}
	err = l.update(t, "/vyos/interfaces/dummy[name=dum7]", `{"vrf":"nonexistent"}`)
	if status.Code(err) != codes.Aborted || !strings.Contains(err.Error(), "nonexistent") {
		t.Errorf("commit failure: %v", err)
	}
	if after := l.routerConfig(t); after != before {
		t.Errorf("refused changes left a trace:\nbefore %s\nafter  %s", before, after)
	}
	// A change after refusals goes through: nothing is pending.
	if err := l.update(t, spare+"/description", `"after refusals"`); err != nil {
		t.Errorf("change after refusals: %v", err)
	}
	l.delete(t, spare+"/description")
}

func TestLabReplaceEntry(t *testing.T) {
	l := start(t)
	entry := "/vyos/interfaces/dummy[name=dum7]"
	if err := l.update(t, entry, `{"description":"one","mtu":1400}`); err != nil {
		t.Fatal(err)
	}
	defer l.delete(t, entry)
	_, err := l.client.Set(t.Context(), &gpb.SetRequest{Replace: []*gpb.Update{{
		Path: gnmitest.Path(entry), Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonVal{JsonVal: []byte(`{"description":"two"}`)}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := l.get(t, entry); err != nil || got != `{"name":"dum7","description":"two"}` {
		t.Errorf("entry = %s, %v", got, err)
	}
}

// Without a confirm the router undoes a change by itself.
func TestLabGuardExpires(t *testing.T) {
	l := start(t)
	if os.Getenv(envSlow) == "" {
		t.Skipf("%s is not set", envSlow)
	}
	cmd := native.Command{Path: []string{"interfaces", "dummy", "dum8", "description", "unconfirmed"}}
	if _, err := l.api.Configure(t.Context(), []native.Command{cmd}, 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.routerConfig(t), "dum8") {
		t.Fatal("the change is not on the router")
	}
	// The gateway sees it through its rereads, and sees it go.
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := l.get(t, "/vyos/interfaces/dummy[name=dum8]"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the gateway does not see the change")
		}
		time.Sleep(time.Second)
	}
	deadline = time.Now().Add(110 * time.Second)
	for strings.Contains(l.routerConfig(t), "dum8") {
		if time.Now().After(deadline) {
			t.Fatal("the router did not revert the change")
		}
		time.Sleep(5 * time.Second)
	}
	time.Sleep(3 * time.Second)
	if _, err := l.get(t, "/vyos/interfaces/dummy[name=dum8]"); status.Code(err) != codes.NotFound {
		t.Errorf("the gateway still serves the reverted change: %v", err)
	}
}

// A change of the router's own API holds once its API answers again.
func TestLabOwnAPIChange(t *testing.T) {
	l := start(t)
	if err := l.update(t, "/vyos/service/https/api/rest/debug", `[null]`); err != nil || !l.routerDebug(t) {
		t.Fatalf("err = %v, on the router: %v", err, l.routerDebug(t))
	}
	l.delete(t, "/vyos/service/https/api/rest/debug")
	if l.routerDebug(t) {
		t.Error("the router still holds the change")
	}
}

// routerDebug reports whether the router holds service https api rest debug.
func (l *lab) routerDebug(t *testing.T) bool {
	t.Helper()
	var config struct {
		Service struct {
			HTTPS struct {
				API struct {
					REST map[string]any `json:"rest"`
				} `json:"api"`
			} `json:"https"`
		} `json:"service"`
	}
	if err := json.Unmarshal([]byte(l.routerConfig(t)), &config); err != nil {
		t.Fatal(err)
	}
	_, ok := config.Service.HTTPS.API.REST["debug"]
	return ok
}
