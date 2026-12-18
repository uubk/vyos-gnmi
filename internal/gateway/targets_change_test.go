package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	kitaccess "github.com/uubk/gnxi-kit/access"
	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/gnxi-kit/store"
	"github.com/uubk/gnxi-kit/testkit"
	native "github.com/uubk/vyos-gnmi/data"
	"github.com/uubk/vyos-gnmi/fleet"
	"github.com/uubk/vyos-gnmi/internal/targettest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// testDefaults are the members of the defaults of the targets files of these
// tests: no guard, no state, the configuration read again every testReread.
var testDefaults = targettest.Shared("guard", "0", "state-poll", "0", "reread", testReread)

const testReread = "50ms"

func TestSecretKeys(t *testing.T) {
	cases := []struct {
		name             string
		was, next        fleet.Keys
		changed, removed map[string][]byte
	}{
		{
			name: "changed key is not removed",
			was:  fleet.Keys{"one": "old", "gone": "old"},
			next: fleet.Keys{"one": "new", "added": "new"},
			changed: map[string][]byte{
				"api-key.one": []byte("new"), "api-key.added": []byte("new"),
			},
			removed: map[string][]byte{"api-key.gone": nil},
		},
		{
			name:    "unchanged",
			was:     fleet.Keys{"one": "same"},
			next:    fleet.Keys{"one": "same"},
			changed: map[string][]byte{}, removed: map[string][]byte{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			changed, removed := keys(c.was, c.next)
			if !reflect.DeepEqual(changed, c.changed) || !reflect.DeepEqual(removed, c.removed) {
				t.Errorf("keys = %#v, %#v; want %#v, %#v", changed, removed, c.changed, c.removed)
			}
		})
	}
}

// listedRouter is a router in force that a targets file with testDefaults
// names: with the key, and its certificate not verified.
func listedRouter(name, address, key string) fleet.Target {
	reread, err := time.ParseDuration(testReread)
	if err != nil {
		panic(err)
	}
	return fleet.Target{Name: name, Address: address, APIKey: key, TLSInsecure: true, Reread: reread, Save: true,
		StateMaxRoutes: 10000, StateMaxBGPPrefixes: 10000, APIKeyID: "gnmi"}
}

// listed writes the targets file of routers, which take the members of
// shared, to a settings directory beside a secrets directory whose
// credentials name an admin. It returns the two as flags and as places.
func listed(t *testing.T, shared targettest.Members, routers ...targettest.Router) ([]string, kitaccess.Places) {
	t.Helper()
	secrets := credentialsFile(t, "token root admin "+tokenAdmin)
	settings := t.TempDir()
	targettest.WriteSettings(t, settings, secrets, shared, routers...)
	return []string{"-secrets", secrets, "-settings", settings},
		kitaccess.Places{Settings: store.Dir(settings), Secrets: store.Dir(secrets)}
}

// inFile reads the targets file of places as the gateway does.
func inFile(t *testing.T, places kitaccess.Places) []fleet.Target {
	t.Helper()
	targets, err := readTargets(t.Context(), places)
	if err != nil {
		t.Fatalf("the targets file: %v", err)
	}
	return targets.inForce
}

// asAdmin is a client of the gateway at addr whose calls carry token.
func asAdmin(t *testing.T, addr, token string) gpb.GNMIClient {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearerToken(token)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return gpb.NewGNMIClient(conn)
}

func TestBootstrapTargets(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: one.Certificate().Raw}))
	pin := fmt.Sprintf("%X", sha256.Sum256(one.Certificate().Raw))
	var log testkit.Buffer
	settings := t.TempDir()
	secrets := credentialsFile(t, "token root admin "+tokenAdmin)
	addr := serve(t, []string{"-insecure", "-settings", settings, "-secrets", secrets}, &log)
	root, ctx := asAdmin(t, addr, tokenAdmin), t.Context()
	places := kitaccess.Places{Settings: store.Dir(settings), Secrets: store.Dir(secrets)}
	if _, err := places.Settings.Load(ctx, targetsKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("targets file before the first Set: %v", err)
	}
	set := func(updates ...*gpb.Update) error {
		_, err := root.Set(ctx, &gpb.SetRequest{Prefix: &gpb.Path{Target: ""}, Update: updates})
		return err
	}
	update := func(path, value string) *gpb.Update {
		return &gpb.Update{Path: gnmitest.Path("/gateway/" + path), Val: stringVal(value)}
	}
	waitForRead := func(name string) {
		t.Helper()
		testkit.Eventually(t, "the fake router's host name via "+name, func() bool {
			resp, err := root.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: name}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}})
			return err == nil && gnmitest.Value(resp.Notification[0].Update[0].Val) == `"one"`
		})
	}
	if err := set(update("defaults/ca", ca), update("defaults/state-poll", "0"),
		update("target[name=ca]/address", one.URL), update("target[name=ca]/api-key", one.Key)); err != nil {
		t.Fatalf("first Set with a CA: %v", err)
	}
	waitForRead("ca")
	if got := inFile(t, places); len(got) != 1 || got[0].Address != one.URL || got[0].APIKey != one.Key {
		t.Fatal("the first Set did not persist the target and its key")
	}
	other := newAuthority(t, "unrelated CA")
	wrongCA := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.cert.Raw}))
	if err := set(update("defaults/ca", wrongCA)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("changing the inherited CA with the stored key: %v", err)
	}
	if err := set(update("target[name=bad-ca]/address", one.URL), update("target[name=bad-ca]/api-key", one.Key),
		update("target[name=bad-ca]/ca", wrongCA)); err != nil {
		t.Fatalf("adding a target with an unrelated CA: %v", err)
	}
	testkit.Eventually(t, "the unrelated CA is rejected", func() bool {
		return strings.Contains(log.String(), "certificate signed by unknown authority")
	})

	if err := set(update("target[name=pin]/address", one.URL), update("target[name=pin]/api-key", one.Key),
		update("target[name=pin]/cert-sha256", pin)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("adding a pin without clearing the inherited CA: %v", err)
	}
	if err := set(update("target[name=pin]/address", one.URL), update("target[name=pin]/api-key", one.Key),
		update("target[name=pin]/ca", ""), update("target[name=pin]/cert-sha256", pin)); err != nil {
		t.Fatalf("adding a pinned target: %v", err)
	}
	waitForRead("pin")
	pinPath := "target[name=pin]/cert-sha256"
	wrong := strings.Repeat("0", 64)
	if err := set(update(pinPath, wrong)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("changing the pin with the stored key: %v", err)
	}
	if err := set(update(pinPath, wrong), update("target[name=pin]/api-key", one.Key)); err != nil {
		t.Fatalf("changing the pin with an explicit key: %v", err)
	}
	testkit.Eventually(t, "the TLS pin mismatch", func() bool {
		return strings.Contains(log.String(), "router certificate SHA-256 mismatch")
	})
}

// An admin adds, changes and removes routers through the gateway's own
// model: the targets file holds the change, with the API keys it was
// given or had, and a subscription to a router changed ends.
func TestTargetsChanged(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	two := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"two"}}`)
	at, places := listed(t, testDefaults, targettest.Router{Name: "one", URL: one.URL, Key: one.Key})
	addr := serving(t, one, append([]string{"-insecure"}, at...), &testkit.Buffer{})
	root, ctx := asAdmin(t, addr, tokenAdmin), t.Context()
	host := func(target string) error {
		_, err := root.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}})
		return err
	}
	set := func(c gpb.GNMIClient, req *gpb.SetRequest) error {
		_, err := c.Set(ctx, req)
		return err
	}
	entry := func(name, address, key string) *gpb.SetRequest {
		return &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=" + name + "]"),
			Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(`{"address":"` + address + `","api-key":"` + key + `","tls-insecure":true}`)}}}}}
	}
	// inFile are the targets in force once the targets file is seen to hold
	// no key.
	inFile := func() []fleet.Target {
		t.Helper()
		raw, err := places.Settings.Load(ctx, targetsKey)
		if err != nil || strings.Contains(string(raw), one.Key) || strings.Contains(string(raw), two.Key) {
			t.Fatalf("the settings hold a key: %v %v", err, strings.Contains(string(raw), one.Key))
		}
		return inFile(t, places)
	}
	testkit.Eventually(t, "the first read of one", func() bool { return host("one") == nil })

	// Subscriptions to one, which its change ends.
	subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	subscribe := func(mode gpb.SubscriptionList_Mode) gpb.GNMI_SubscribeClient {
		stream, err := root.Subscribe(subCtx)
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
			Prefix: &gpb.Path{Target: "one"}, Mode: mode, Subscription: []*gpb.Subscription{{Path: gnmitest.Path("/vyos/system/host-name"), Mode: gpb.SubscriptionMode_ON_CHANGE}},
		}}}); err != nil {
			t.Fatal(err)
		}
		for {
			resp, err := stream.Recv()
			if err != nil {
				t.Fatal(err)
			}
			if resp.GetSyncResponse() {
				return stream
			}
		}
	}
	streams := map[string]gpb.GNMI_SubscribeClient{"STREAM": subscribe(gpb.SubscriptionList_STREAM), "POLL": subscribe(gpb.SubscriptionList_POLL)}

	if err := set(asAdmin(t, addr, tokenWrite), entry("two", two.URL, two.Key)); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a change of the routers as read-write: %v", err)
	}
	refused := []struct {
		name string
		req  *gpb.SetRequest
	}{
		{"no key", entry("two", two.URL, "")},
		{"a redacted key of a new router", entry("two", two.URL, fleet.Redacted)},
		{"no URL", entry("two", "192.0.2.9", two.Key)},
		{"a bad name", entry("tw o", two.URL, two.Key)},
		{"a redacted key of a router moved", entry("one", two.URL, fleet.Redacted)},
		{"a router moved without a key", entry("one", two.URL, "")},
	}
	for _, r := range refused {
		if err := set(root, r.req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", r.name, err)
		}
		if got := inFile(); len(got) != 1 {
			t.Errorf("%s: the targets file holds %+v", r.name, got)
		}
	}

	// The schema gives a name and an address to a target alone.
	for path, value := range map[string]*gpb.TypedValue{
		"/gateway/defaults/name":    stringVal("core-9"),
		"/gateway/defaults/address": stringVal(one.URL),
		"/gateway/defaults/api-key": stringVal(two.Key),
	} {
		if err := set(root, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(path), Val: value}}}); status.Code(err) != codes.NotFound {
			t.Errorf("%s: %v, want NotFound", path, err)
		}
	}

	if err := set(root, entry("two", two.URL, two.Key)); err != nil {
		t.Fatalf("adding two: %v", err)
	}
	testkit.Eventually(t, "the first read of two", func() bool { return host("two") == nil })
	resp, err := root.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/gateway")}})
	if err != nil || strings.Contains(gnmitest.Value(resp.Notification[0].Update[0].Val), two.Key) {
		t.Errorf("the gateway's targets: %v %v", resp, err)
	}
	if got := inFile(); len(got) != 2 || got[1] != listedRouter("two", two.URL, two.Key) {
		t.Errorf("after adding two, the targets file holds %+v", got)
	}

	// One with its certificate checked: its key stays, the router is
	// started again, and the subscription to it ends.
	if err := set(root, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=one]/tls-insecure"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: false}}}}}); err != nil {
		t.Fatalf("changing one: %v", err)
	}
	for mode, stream := range streams {
		if _, err := stream.Recv(); status.Code(err) != codes.Unavailable || errors.Is(err, io.EOF) {
			t.Errorf("the %s subscription to one after its change: %v", mode, err)
		}
	}
	if got := inFile(); len(got) != 2 || got[0].Address != one.URL || got[0].APIKey != one.Key || got[0].TLSInsecure {
		t.Errorf("after changing one, the targets file holds %+v", got)
	}
	testkit.Eventually(t, "one failing on its certificate", func() bool {
		resp, err := root.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/gateway-oper/target[name=one]/reachable")}})
		return err == nil && gnmitest.Value(resp.Notification[0].Update[0].Val) == "false"
	})

	if err := set(root, &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/gateway/target[name=two]")}}); err != nil {
		t.Fatalf("removing two: %v", err)
	}
	if err := host("two"); status.Code(err) != codes.NotFound {
		t.Errorf("Get of two once removed: %v", err)
	}
	if got := inFile(); len(got) != 1 || got[0].Name != "one" {
		t.Errorf("after removing two, the targets file holds %+v", got)
	}
	if _, err := places.Secrets.Load(ctx, targettest.APIKeyPrefix+"two"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key of two removed: %v", err)
	}

	// The last router leaves too.
	if err := set(root, &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/gateway/target[name=one]")}}); err != nil {
		t.Fatalf("removing one: %v", err)
	}
	if err := host("one"); status.Code(err) != codes.NotFound {
		t.Errorf("Get of one once removed: %v", err)
	}
	if got := inFile(); len(got) != 0 {
		t.Errorf("after removing every router, the targets file holds %+v", got)
	}
	if _, err := places.Secrets.Load(ctx, targettest.APIKeyPrefix+"one"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key of one removed: %v", err)
	}
}

// The defaults hold for every router that states none of their own, and a
// change of them starts again those alone; a router keeps the key that is its
// own.
func TestTargetsDefaults(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	two := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"two"}}`)
	at, places := listed(t, targettest.Shared("guard", "0", "state-poll", "0"),
		targettest.Router{Name: "one", URL: one.URL, Key: one.Key}, targettest.Router{Name: "two", URL: two.URL, Key: two.Key})
	var log testkit.Buffer
	addr := serving(t, one, append([]string{"-insecure"}, at...), &log)
	root, ctx := asAdmin(t, addr, tokenAdmin), t.Context()
	host := func(target string) error {
		_, err := root.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}})
		return err
	}
	set := func(req *gpb.SetRequest) error {
		_, err := root.Set(ctx, req)
		return err
	}
	update := func(path, json string) error {
		return set(&gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(path),
			Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(json)}}}}})
	}
	// own reads the gateway's own model below path, "" for all of it.
	own := func(path string) string {
		t.Helper()
		resp, err := root.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/gateway" + path)}})
		if err != nil {
			t.Fatalf("the gateway's %s: %v", path, err)
		}
		return gnmitest.Value(resp.Notification[0].Update[0].Val)
	}
	// restarts counts how often a change of the targets started the router
	// again.
	restarts := func(target string) int {
		return strings.Count(log.String(), `msg="stopping a router of the targets" target=`+target)
	}
	for _, name := range []string{"one", "two"} {
		testkit.Eventually(t, "the first read of "+name, func() bool { return host(name) == nil })
	}
	if got := own("/defaults"); got != `{"guard":"0","state-poll":"0"}` {
		t.Errorf("the defaults: %s", got)
	}
	if got := own(""); got != `{"defaults":{"guard":"0","state-poll":"0"},"target":[`+
		`{"name":"one","address":"`+one.URL+`","api-key":"redacted","tls-insecure":true},{"name":"two","address":"`+two.URL+`","api-key":"redacted","tls-insecure":true}]}` {
		t.Errorf("the gateway's targets:\n%s", got)
	}

	// Both take the reread of the defaults: a change of it starts both again.
	if err := update("/gateway/defaults/reread", `"2s"`); err != nil {
		t.Fatalf("the reread of the defaults: %v", err)
	}
	if one, two := restarts("one"), restarts("two"); one != 1 || two != 1 {
		t.Errorf("after the defaults: one %d, two %d times started again, want 1 and 1", one, two)
	}
	if got := own("/defaults/reread"); got != `"2s"` {
		t.Errorf("the reread of the defaults: %s", got)
	}

	// Two states a reread of its own: the defaults leave it alone.
	if err := update("/gateway/target[name=two]/reread", `"3s"`); err != nil {
		t.Fatalf("the reread of two: %v", err)
	}
	if err := update("/gateway/defaults/reread", `"4s"`); err != nil {
		t.Fatalf("the reread of the defaults: %v", err)
	}
	if one, two := restarts("one"), restarts("two"); one != 2 || two != 2 {
		t.Errorf("after two states its own: one %d, two %d times started again, want 2 and 2", one, two)
	}
	raw, err := places.Settings.Load(ctx, targetsKey)
	var doc fleet.Doc
	if err == nil {
		doc, err = fleet.ParseFile(raw)
	}
	if err != nil || doc.Defaults.Reread == nil || *doc.Defaults.Reread != "4s" || doc.Targets[1].Reread == nil || *doc.Targets[1].Reread != "3s" {
		t.Errorf("the targets file: %s %v", raw, err)
	}
	if got := inFile(t, places); got[0].Reread != 4*time.Second || got[1].Reread != 3*time.Second {
		t.Errorf("the routers in force: %+v", got)
	}

	// A member that does not fit is refused, and nothing changes.
	if err := update("/gateway/defaults/guard", `"90s"`); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "guard takes") {
		t.Errorf("a guard with seconds in the defaults: %v", err)
	}

	// A router keeps its key: a Set that removes it is refused, and nothing
	// changes. The defaults have none to give.
	if err := set(&gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/gateway/target[name=two]/api-key")}}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "two has no api-key") {
		t.Errorf("removing the key of two: %v", err)
	}
	if err := update("/gateway/defaults/api-key", `"`+two.Key+`"`); status.Code(err) != codes.NotFound {
		t.Errorf("a key in the defaults: %v", err)
	}
	if _, err := places.Secrets.Load(ctx, targettest.APIKeyPrefix+"two"); err != nil || restarts("two") != 2 {
		t.Errorf("after the refused changes: the key of two %v, two started again %d times", err, restarts("two"))
	}
}

// stringVal is the value of a leaf that is a string.
func stringVal(s string) *gpb.TypedValue {
	return &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: s}}
}

// A router changed while a change of it is in progress is served until
// that change ends and its replacement is in: it is never NotFound.
func TestTargetChangedWhileBusy(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one"}}`)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	one.OnConfigure = func([]native.Command, int) error {
		select {
		case entered <- struct{}{}:
			<-release
		default:
		}
		return nil
	}
	at, places := listed(t, testDefaults, targettest.Router{Name: "one", URL: one.URL, Key: one.Key})
	addr := serving(t, one, append([]string{"-insecure"}, at...), &testkit.Buffer{})
	// Before the gateway stops, which waits for the change in progress.
	var releasing sync.Once
	free := func() { releasing.Do(func() { close(release) }) }
	t.Cleanup(free)
	admin, ctx := asAdmin(t, addr, tokenAdmin), t.Context()
	get := func() error {
		_, err := admin.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: "one"}, Path: []*gpb.Path{gnmitest.Path("/vyos/system/host-name")}})
		return err
	}
	testkit.Eventually(t, "the first read of one", func() bool { return get() == nil })

	set := func(req *gpb.SetRequest) <-chan error {
		done := make(chan error, 1)
		go func() {
			done <- func() error {
				_, err := admin.Set(ctx, req)
				return err
			}()
		}()
		return done
	}
	busy := set(&gpb.SetRequest{Prefix: &gpb.Path{Target: "one"}, Update: []*gpb.Update{{Path: gnmitest.Path("/vyos/system/host-name"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "busy"}}}}})
	<-entered
	changed := set(&gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=one]/tls-insecure"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: false}}}}})
	for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); {
		if err := get(); status.Code(err) == codes.NotFound {
			t.Fatalf("one while its change drains: %v", err)
		}
	}
	// A change of the routers whose caller gives up while it waits is not
	// made.
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	late := `{"address":"` + one.URL + `","api-key":"` + one.Key + `","tls-insecure":true}`
	if _, err := admin.Set(short, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=late]"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: []byte(late)}}}}}); status.Code(err) != codes.DeadlineExceeded {
		t.Errorf("a change of the routers given up: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	free()
	if err := <-busy; err != nil {
		t.Errorf("the change in progress: %v", err)
	}
	if err := <-changed; err != nil {
		t.Errorf("the change of one: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if targets := inFile(t, places); len(targets) != 1 {
		t.Errorf("the targets file holds %+v: the change given up was made", targets)
	}
}

// A router started again keeps the unconfirmed change of the one before:
// the router reverts it whichever device asks it.
func TestTargetChangedWhilePending(t *testing.T) {
	one := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"one","config-management":{"commit-confirm":{"action":"reload"}}}}`)
	one.OnConfirm = func() error { return errors.New("the confirm is lost") }
	at, _ := listed(t, targettest.Shared("guard", "1m", "state-poll", "0"), targettest.Router{Name: "one", URL: one.URL, Key: one.Key})
	addr := serving(t, one, append([]string{"-insecure"}, at...), &testkit.Buffer{})
	admin, ctx := asAdmin(t, addr, tokenAdmin), t.Context()
	oper := func(leaf string) string {
		resp, err := admin.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/gateway-oper/target[name=one]/" + leaf)}})
		if err != nil {
			return ""
		}
		return gnmitest.Value(resp.Notification[0].Update[0].Val)
	}
	testkit.Eventually(t, "the first read of one", func() bool { return oper("reachable") == "true" })
	if _, err := admin.Set(ctx, &gpb.SetRequest{Prefix: &gpb.Path{Target: "one"}, Update: []*gpb.Update{{Path: gnmitest.Path("/vyos/system/host-name"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "unconfirmed"}}}}}); err == nil {
		t.Fatal("a change whose confirm is lost succeeded")
	}
	testkit.Eventually(t, "one pending", func() bool { return oper("pending-until") != "" })
	pending := oper("pending-until")
	if _, err := admin.Set(ctx, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=one]/tls-insecure"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: false}}}}}); err != nil {
		t.Fatalf("changing one: %v", err)
	}
	testkit.Eventually(t, "one failing on its certificate", func() bool { return oper("reachable") == "false" })
	if got := oper("pending-until"); got != pending {
		t.Errorf("pending-until of one started again = %q, want %q", got, pending)
	}
}
