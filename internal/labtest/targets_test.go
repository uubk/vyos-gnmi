package labtest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/fleet"
	"github.com/uubk/vyos-gnmi/v2/internal/targettest"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

const (
	lab1Name = "lab1"
	hostName = "/vyos/system/host-name"
)

// One gateway serves lab1, gains lab2 through its own model, changes lab2
// alone, and loses it again.
func TestLabTargets(t *testing.T) {
	url1, key1 := Router(t)
	url2, key2 := lab2(t)
	secrets, settings := t.TempDir(), t.TempDir()
	targettest.WriteSettings(t, settings, secrets, shared, targettest.Router{Name: lab1Name, URL: url1, Key: key1})
	file := filepath.Join(settings, targettest.TargetsFile)
	g := runGateway(t, settings, secrets, nil)
	ctx := t.Context()
	get := func(target, path string) (string, error) {
		resp, err := g.Client.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: target}, Path: []*gpb.Path{gnmitest.Path(path)}})
		if err != nil {
			return "", err
		}
		return gnmitest.Value(resp.Notification[0].Update[0].Val), nil
	}
	set := func(target string, req *gpb.SetRequest) error {
		req.Prefix = &gpb.Path{Target: target}
		_, err := g.Client.Set(ctx, req)
		return err
	}
	await := func(what, target, path, want string) {
		t.Helper()
		testkit.Within(t, firstRead, what, func() bool {
			got, err := get(target, path)
			return err == nil && got == want
		})
	}
	// inFile is the targets file as the gateway reads it.
	inFile := func() fleet.Doc {
		t.Helper()
		doc, err := fleet.ParseFile(mustRead(t, file))
		if err != nil {
			t.Fatalf("the targets file: %v", err)
		}
		return doc
	}

	await("the first read of lab1", lab1Name, hostName, `"lab1"`)
	if _, err := get(lab2Name, hostName); status.Code(err) != codes.NotFound {
		t.Fatalf("lab2 before it is added: %v", err)
	}

	// A router is added with the key of its own, which the Set writes to
	// the secrets.
	entry, err := json.Marshal(map[string]any{"address": url2, "api-key": key2, "tls-insecure": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := set("", &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=" + lab2Name + "]"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: entry}}}}}); err != nil {
		t.Fatalf("adding lab2: %v", err)
	}
	await("the first read of lab2", lab2Name, hostName, `"lab2"`)
	oper := "/gateway-oper/target[name=" + lab2Name + "]"
	await("lab2 reachable", "", oper+"/reachable", "true")
	if got, err := get("", oper+"/software-version"); err != nil || got != `"`+vyos.Pinned().Pin.Version+`"` {
		t.Errorf("software-version of lab2 = %s, %v", got, err)
	}
	if got, err := get("", "/gateway"); err != nil || strings.Contains(got, key2) || !strings.Contains(got, fleet.Redacted) {
		t.Errorf("the gateway's targets: %s, %v", got, err)
	}
	if raw, err := os.ReadFile(filepath.Join(secrets, targettest.APIKeyPrefix+lab2Name)); err != nil || string(raw) != key2 || strings.Contains(string(mustRead(t, file)), key2) {
		t.Error("after adding lab2, its API key is not in the secrets alone")
	}
	if got := inFile(); len(got.Targets) != 2 || got.Targets[1].Name != lab2Name {
		t.Errorf("after adding lab2, the targets file holds %d targets", len(got.Targets))
	}

	// A change of lab2 reaches lab2 alone.
	text := "gateway of two " + time.Now().Format(time.RFC3339Nano)
	// Not a description of an interface, which LLDP may tell lab1. VyOS
	// 2026.11.26-0016-rolling keeps banner when its last leaf is deleted.
	banner := "/vyos/system/login/banner"
	path := banner + "/post-login"
	if err := set(lab2Name, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(path),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: text}}}}}); err != nil {
		t.Fatalf("a change of lab2: %v", err)
	}
	// Before the gateway stops; after the removal of lab2 it is NotFound.
	t.Cleanup(func() {
		_, err := g.Client.Set(context.Background(), &gpb.SetRequest{Prefix: &gpb.Path{Target: lab2Name}, Delete: []*gpb.Path{gnmitest.Path(banner)}})
		if err != nil && status.Code(err) != codes.NotFound {
			t.Errorf("lab2 keeps the banner: %v", err)
		}
	})
	for _, r := range []struct {
		name, url, key string
		holds          bool
	}{{lab1Name, url1, key1, false}, {lab2Name, url2, key2, true}} {
		raw, err := vyosapi.New(r.url, r.key, Client(time.Minute)).Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), text) != r.holds {
			t.Errorf("%s holds the banner: %t, want %t", r.name, !r.holds, r.holds)
		}
	}
	if err := set(lab2Name, &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path(banner)}}); err != nil {
		t.Errorf("deleting the banner of lab2: %v", err)
	}

	// A subscription to lab2, which its removal ends.
	subCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stream, err := g.Client.Subscribe(subCtx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Prefix: &gpb.Path{Target: lab2Name}, Subscription: []*gpb.Subscription{{Path: gnmitest.Path(hostName), Mode: gpb.SubscriptionMode_ON_CHANGE}},
	}}}); err != nil {
		t.Fatal(err)
	}
	for {
		resp, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if resp.GetSyncResponse() {
			break
		}
	}
	if err := set("", &gpb.SetRequest{Delete: []*gpb.Path{gnmitest.Path("/gateway/target[name=" + lab2Name + "]")}}); err != nil {
		t.Fatalf("removing lab2: %v", err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Errorf("the subscription to lab2 after its removal: %v", err)
	}
	if _, err := get(lab2Name, hostName); status.Code(err) != codes.NotFound {
		t.Errorf("lab2 after its removal: %v", err)
	}
	if got, err := get(lab1Name, hostName); err != nil || got != `"lab1"` {
		t.Errorf("lab1 after the removal of lab2: %s, %v", got, err)
	}
	if got := inFile(); len(got.Targets) != 1 || got.Targets[0].Name != lab1Name {
		t.Errorf("after removing lab2, the targets file holds %d targets", len(got.Targets))
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
