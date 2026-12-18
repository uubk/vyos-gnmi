package vyosapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	native "github.com/uubk/vyos-gnmi/v2/data"
	"github.com/uubk/vyos-gnmi/v2/internal/labtest"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// labClient talks to the lab router, with its key unless key is given.
func labClient(t *testing.T, key string) *vyosapi.Client {
	t.Helper()
	url, labKey := labtest.Router(t)
	if key == "" {
		key = labKey
	}
	return vyosapi.New(url, key, labtest.Client(2*time.Minute))
}

func TestLabClient(t *testing.T) {
	ctx := context.Background()
	c := labClient(t, "")
	version, err := c.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if version != vyos.Pinned().Pin.Version {
		t.Errorf("the lab router runs %s, the pin is %s", version, vyos.Pinned().Pin.Version)
	}
	description := []string{"interfaces", "dummy", "dum9", "description"}
	odd := "a b c #d ü"
	if _, err := c.Configure(ctx, []native.Command{{Path: append(description, odd)}}, 0); err != nil {
		t.Fatal(err)
	}
	config, err := c.Config(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tree, _, err := native.FromVyOS(vyos.Pinned().Root, config)
	if err != nil {
		t.Fatal(err)
	}
	p, err := data.Resolve(vyos.Pinned().Root, []data.Elem{{Name: "vyos"}, {Name: "interfaces"}, {Name: "dummy", Keys: map[string]string{"name": "dum9"}}, {Name: "description"}})
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := data.Lookup(tree, p); !ok || n.Values()[0] != odd {
		t.Errorf("description read back = %v", n)
	}
	if _, err := c.Configure(ctx, []native.Command{{Delete: true, Path: []string{"interfaces", "dummy", "dum9"}}}, 0); err != nil {
		t.Fatal(err)
	}
	if stopped, err := c.Confirm(ctx); err != nil || stopped {
		t.Errorf("Confirm with nothing pending: stopped %v, %v", stopped, err)
	}

	var apiErr *vyosapi.Error
	// VyOS 2026.11.26-0016-rolling takes no quote in a value.
	_, err = c.Configure(ctx, []native.Command{{Path: append(description, `a "b"`)}}, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(apiErr.Message, "double quote") {
		t.Errorf("double quote in a value: %v", err)
	}
	_, err = c.Configure(ctx, []native.Command{{Path: append(description, `a 'b'`)}}, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(apiErr.Message, "single quote") {
		t.Errorf("single quote in a value: %v", err)
	}
	// A regex constraint matches the whole value: the schema's enumerations rest on it.
	_, err = c.Configure(ctx, []native.Command{{Path: []string{"interfaces", "ethernet", "eth1", "duplex", "xfull"}}}, 0)
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || apiErr.CommitFailed || !strings.Contains(apiErr.Message, "Set failed") {
		t.Errorf("value outside an enumeration: %v", err)
	}
	_, err = c.Configure(ctx, []native.Command{{Path: []string{"interfaces", "dummy", "dum9", "vrf", "nonexistent"}}}, 0)
	if !errors.As(err, &apiErr) || !apiErr.CommitFailed {
		t.Errorf("commit failure: %v", err)
	}
	if _, err := labClient(t, "wrong").Config(ctx); !errors.As(err, &apiErr) || apiErr.Status != 401 {
		t.Errorf("wrong key: %v", err)
	}
}

func TestLabQuery(t *testing.T) {
	ctx := context.Background()
	c := labClient(t, "")
	raw, err := c.Query(ctx, "ShowSummaryInterfaces", "")
	if err != nil {
		t.Fatal(err)
	}
	var interfaces []struct {
		Name string `json:"ifname"`
	}
	if err := json.Unmarshal(raw, &interfaces); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	if !slices.ContainsFunc(interfaces, func(i struct {
		Name string `json:"ifname"`
	}) bool {
		return i.Name == "eth0"
	}) {
		t.Errorf("no eth0 in %s", raw)
	}

	_, err = labClient(t, "not-the-key").Query(ctx, "ShowSummaryInterfaces", "")
	var e *vyosapi.Error
	if !errors.As(err, &e) || e.Status != 401 {
		t.Errorf("wrong key: %v", err)
	}

	_, err = c.Query(ctx, "ShowLacpNeighborsBonding", "")
	var qe *vyosapi.QueryError
	if !errors.As(err, &qe) || qe.Unconfigured || qe.Name == "" {
		t.Errorf("LACP without a bond: %v", err)
	}
}
