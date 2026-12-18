package vyosfake_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

func TestExpire(t *testing.T) {
	r := vyosfake.New(t, "v", `{"system":{"host-name":"a"}}`)
	if err := r.Apply([]native.Command{{Path: []string{"system", "host-name", "b"}}}, 1); err != nil {
		t.Fatal(err)
	}
	if !r.Pending() || r.Config() != `{"system":{"host-name":"b"}}` {
		t.Fatalf("pending %v, config %s", r.Pending(), r.Config())
	}
	r.Expire()
	if r.Pending() || r.Config() != `{"system":{"host-name":"a"}}` {
		t.Errorf("after Expire: pending %v, config %s", r.Pending(), r.Config())
	}
}

func TestSingleValueOfAList(t *testing.T) {
	r := vyosfake.New(t, "v", `{}`)
	if err := r.Apply([]native.Command{{Path: []string{"interfaces", "ethernet", "eth0", "address", "dhcp"}}}, 0); err != nil {
		t.Fatal(err)
	}
	if got, want := r.Config(), `{"interfaces":{"ethernet":{"eth0":{"address":"dhcp"}}}}`; got != want {
		t.Errorf("config = %s, want %s", got, want)
	}
}

// The commands native.Commands gives for two configurations turn a router
// that holds the first into one that holds the second.
func TestCommandsRoundTrip(t *testing.T) {
	root := vyos.Pinned().Root
	docs := []string{
		`{}`,
		`{"system":{"host-name":"a"}}`,
		`{"system":{"host-name":"b"},"service":{"ssh":{}}}`,
		`{"interfaces":{"ethernet":{"eth0":{"address":["10.0.0.1/24","dhcp"],"mtu":"1500","disable":{}},"eth1":{}}}}`,
		`{"interfaces":{"ethernet":{"eth0":{"address":["dhcp","10.0.0.1/24"],"description":"a b c #d\nü"}},"dummy":{"dum0":{}}}}`,
		`{"interfaces":{"ethernet":{"eth1":{"address":"dhcp","offload":{"gro":{}}}},"tunnel":{"tun0":{"6rd-prefix":"2001:db8::/32"}}},"system":{}}`,
	}
	for _, from := range docs {
		for _, to := range docs {
			old, _, err := native.FromVyOS(root, []byte(from))
			if err != nil {
				t.Fatal(err)
			}
			want, _, err := native.FromVyOS(root, []byte(to))
			if err != nil {
				t.Fatal(err)
			}
			r := vyosfake.New(t, "v", from)
			if err := r.Apply(native.Commands(old, want), 0); err != nil {
				t.Errorf("%s -> %s: %v", from, to, err)
				continue
			}
			got, unknown, err := native.FromVyOS(root, []byte(r.Config()))
			if err != nil || len(unknown) > 0 {
				t.Fatalf("%s -> %s: %v %v", from, to, err, unknown)
			}
			if g, w := string(data.RootJSON(got, false)), string(data.RootJSON(want, false)); g != w {
				t.Errorf("%s -> %s:\n got %s\nwant %s", from, to, g, w)
			}
		}
	}
}

// graphql posts a GraphQL document and returns the status and the answer.
func graphql(t *testing.T, r *vyosfake.Router, document string) (int, any) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": document})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := r.Client().Post(r.URL+"/graphql", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var answer any
	if err := json.Unmarshal(raw, &answer); err != nil {
		// A text.
		return resp.StatusCode, string(raw)
	}
	return resp.StatusCode, answer
}

func document(name, key string) string {
	return `query { ` + name + `(data: {key: "` + key + `"}) { success errors op_mode_error { name message vyos_code } data { result } } }`
}

// recorded is an answer recorded from a lab router.
func recorded(t *testing.T, file string) any {
	t.Helper()
	raw, err := os.ReadFile("../../state/testdata/lab/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var answer any
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// The fake answers as the lab router did.
func TestGraphQLAnswers(t *testing.T) {
	r := vyosfake.New(t, "v", `{}`)
	r.SetQuery("ShowSummaryInterfaces", "", `[]`)
	r.SetQueryError("ShowNeighborsLldp", "", "UnconfiguredSubsystem", "LLDP is not configured")

	status, got := graphql(t, r, document("ShowSummaryInterfaces", "wrong"))
	if want := recorded(t, "wrong-key.json"); status != 200 || !reflect.DeepEqual(got, want) {
		t.Errorf("wrong key: %d %v\nwant %v", status, got, want)
	}
	status, got = graphql(t, r, document("ShowNeighborsLldp", r.Key))
	if want := recorded(t, "unconfigured.json"); status != 200 || !reflect.DeepEqual(got, want) {
		t.Errorf("unconfigured: %d %v\nwant %v", status, got, want)
	}
	r.SetQueryError("ShowSaIpsec", "", "UnconfiguredSubsystem", "IPsec not initialized")
	status, got = graphql(t, r, document("ShowSaIpsec", r.Key))
	if want := recorded(t, "ipsec-unconfigured.json"); status != 200 || !reflect.DeepEqual(got, want) {
		t.Errorf("without IPsec: %d %v\nwant %v", status, got, want)
	}
	r.SetQueryError("ShowServerPoolStatisticsDhcp", "family: inet", "UnconfiguredSubsystem", "DHCP server is not configured")
	status, got = graphql(t, r, `query { ShowServerPoolStatisticsDhcp(data: {key: "`+r.Key+`", family: inet}) { success errors op_mode_error { name message vyos_code } data { result } } }`)
	if want := recorded(t, "dhcp-unconfigured.json"); status != 200 || !reflect.DeepEqual(got, want) {
		t.Errorf("without a DHCP server: %d %v\nwant %v", status, got, want)
	}
	status, got = graphql(t, r, document("ShowNothing", r.Key))
	if status != 400 || got.(map[string]any)["errors"] == nil {
		t.Errorf("unknown query: %d %v", status, got)
	}
	r.SetQueryStatus("ShowServerLeasesDhcp", "", 500, "Traceback")
	status, got = graphql(t, r, document("ShowServerLeasesDhcp", r.Key))
	if status != 500 || got != "Traceback\n" {
		t.Errorf("a query that fails: %d %v", status, got)
	}
	r.SetGraphQL(false)
	status, got = graphql(t, r, document("ShowSummaryInterfaces", r.Key))
	if want := map[string]any{"detail": "Not Found"}; status != 404 || !reflect.DeepEqual(got, want) {
		t.Errorf("without GraphQL: %d %v", status, got)
	}
}

func TestGraphQLHook(t *testing.T) {
	r := vyosfake.New(t, "v", `{}`)
	r.SetQuery("ShowNeighbor", "family: inet, state: stale", `[]`)
	var seen []string
	r.OnQuery = func(name, args string) { seen = append(seen, name+"|"+args) }
	doc := `query { ShowNeighbor(data: {key: "` + r.Key + `", family: inet, state: stale}) { success errors op_mode_error { name message vyos_code } data { result } } }`
	if status, _ := graphql(t, r, doc); status != 200 {
		t.Fatalf("status %d", status)
	}
	if !reflect.DeepEqual(seen, []string{"ShowNeighbor|family: inet, state: stale"}) || r.Queries() != 1 {
		t.Errorf("seen %v, queries %d", seen, r.Queries())
	}
}

// reporter collects what the fake reports as a failed test.
type reporter struct {
	testing.TB
	errors []string
}

func (r *reporter) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestGraphQLRefusesMutation(t *testing.T) {
	rep := &reporter{TB: t}
	r := vyosfake.New(rep, "v", `{}`)
	status, _ := graphql(t, r, `mutation { SaveConfigFile(data: {key: "`+r.Key+`"}) { success } }`)
	if status != 400 || len(rep.errors) != 1 || !strings.Contains(rep.errors[0], "mutation") {
		t.Errorf("status %d, reported %v", status, rep.errors)
	}
}
