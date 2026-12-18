package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/gnxi-kit/testkit"
	native "github.com/uubk/vyos-gnmi/data"
	"github.com/uubk/vyos-gnmi/internal/targettest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// scrape reads the answer of the metrics listener to the path.
func scrape(t *testing.T, addr net.Addr, path string) (int, string) {
	t.Helper()
	resp, err := http.Get("http://" + addr.String() + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// -metrics-listen serves the metrics, whether the process runs, and for
// each router whether its configuration is read: a router that cannot be
// reached takes the gateway from the others in nothing. The calls are
// counted by the router they reached, and the changes by their outcome.
func TestMetrics(t *testing.T) {
	up := vyosfake.New(t, vyos.Pinned().Pin.Version, routerConfig)
	secrets, settings := t.TempDir(), t.TempDir()
	targettest.WriteSettings(t, settings, secrets, targettest.Shared("guard", "0", "state-poll", "0"),
		targettest.Router{Name: "up", URL: up.URL, Key: up.Key}, targettest.Router{Name: "down", URL: "https://" + vyosfake.RefusingAddr(t), Key: "key-down-41fa"})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan [2]net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"-insecure", "-listen", "127.0.0.1:0", "-metrics-listen", "127.0.0.1:0", "-settings", settings, "-secrets", secrets},
			io.Discard, func(gNMI, metrics net.Addr) { served <- [2]net.Addr{gNMI, metrics} })
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	var gNMI, metrics net.Addr
	select {
	case l := <-served:
		gNMI, metrics = l[0], l[1]
	case err := <-done:
		done <- err // for the cleanup
		t.Fatalf("the gateway does not start: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway does not start")
	}
	if gNMI == nil || metrics == nil {
		t.Fatalf("the gateway serves on %v and %v", gNMI, metrics)
	}

	if code, body := scrape(t, metrics, "/healthz"); code != http.StatusOK || body != "ok\n" {
		t.Errorf("healthz: %d %q", code, body)
	}
	testkit.Eventually(t, "up read", func() bool {
		_, body := scrape(t, metrics, "/readyz?target=up")
		return body == "up: ok\n"
	})
	for path, want := range map[string]struct {
		code int
		body string
	}{
		"/readyz":               {http.StatusOK, "up: ok\ndown: nothing is loaded yet\n"},
		"/readyz?target=up":     {http.StatusOK, "up: ok\n"},
		"/readyz?target=down":   {http.StatusServiceUnavailable, "down: nothing is loaded yet\n"},
		"/readyz?target=nobody": {http.StatusNotFound, "no target nobody\n"},
	} {
		if code, body := scrape(t, metrics, path); code != want.code || body != want.body {
			t.Errorf("%s: %d %q, want %d %q", path, code, body, want.code, want.body)
		}
	}

	opts := append(targettest.Target("up"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	conn, err := grpc.NewClient(gNMI.String(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c, ctx := gpb.NewGNMIClient(conn), t.Context()
	// Capabilities reaches no router.
	if _, err := c.Capabilities(ctx, &gpb.CapabilityRequest{}); err != nil {
		t.Fatal(err)
	}
	// A call that names a router the gateway does not serve is refused and
	// counted for the gateway.
	if _, err := c.Get(ctx, &gpb.GetRequest{Prefix: &gpb.Path{Target: "nobody"}, Path: []*gpb.Path{gnmitest.Path("/vyos")}}); err == nil {
		t.Error("Get of a router the gateway does not serve")
	}
	describe := "/vyos/interfaces/dummy[name=dum0]/description"
	set := func(path string, val *gpb.TypedValue) error {
		_, err := c.Set(ctx, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(path), Val: val}}})
		return err
	}
	if err := set(describe, stringVal("x")); err != nil {
		t.Errorf("a change that holds: %v", err)
	}
	if err := set(describe, stringVal("x")); err != nil {
		t.Errorf("a change the router holds already: %v", err)
	}
	// A change the router refuses.
	up.OnConfigure = func([]native.Command, int) error { return errors.New("Configuration path is not valid") }
	if err := set(describe, stringVal("y")); err == nil {
		t.Error("a change the router refuses was made")
	}

	_, body := scrape(t, metrics, "/metrics")
	for _, want := range []string{
		"# TYPE vyos_gnmi_config_loaded gauge",
		`vyos_gnmi_config_loaded{target="up"} 1`,
		`vyos_gnmi_config_loaded{target="down"} 0`,
		"# TYPE vyos_gnmi_config_last_read_timestamp_seconds gauge",
		`vyos_gnmi_config_last_read_timestamp_seconds{target="up"}`,
		"# TYPE vyos_gnmi_config_read_failures_total counter",
		`vyos_gnmi_config_read_failures_total{target="up"} 0`,
		`vyos_gnmi_config_read_failures_total{target="down"}`,
		"# TYPE vyos_gnmi_sets_total counter",
		`vyos_gnmi_sets_total{target="up",outcome="applied"} 2`,
		`vyos_gnmi_sets_total{target="up",outcome="refused"} 1`,
		`vyos_gnmi_rpcs_total{target="up",service="gnmi.gNMI",method="Set",code="OK"} 2`,
		`vyos_gnmi_rpcs_total{target="up",service="gnmi.gNMI",method="Set",code="InvalidArgument"} 1`,
		`vyos_gnmi_rpcs_total{target="",service="gnmi.gNMI",method="Capabilities",code="OK"} 1`,
		`vyos_gnmi_rpcs_total{target="",service="gnmi.gNMI",method="Get",code="InvalidArgument"} 1`,
		`vyos_gnmi_rpc_duration_seconds_count{target="up",service="gnmi.gNMI",method="Set"} 3`,
		"vyos_gnmi_build_info{",
		"vyos_gnmi_start_time_seconds ",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the metrics lack %s:\n%s", want, body)
		}
	}
	for _, secret := range []string{up.Key, "key-down-41fa"} {
		if strings.Contains(body, secret) {
			t.Errorf("the metrics hold the secret %q", secret)
		}
	}
}
