package vyosapi_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

func TestQuery(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetQuery("ShowSummaryInterfaces", "", `[{"ifname":"eth0","mtu":1500}]`)
	r.SetQuery("ShowNeighbor", "family: inet, state: stale", `[{"dst":"192.0.2.1"}]`)
	got, err := c.Query(context.Background(), "ShowSummaryInterfaces", "")
	if err != nil || string(got) != `[{"ifname":"eth0","mtu":1500}]` {
		t.Errorf("result = %s, %v", got, err)
	}
	got, err = c.Query(context.Background(), "ShowNeighbor", "family: inet, state: stale")
	if err != nil || string(got) != `[{"dst":"192.0.2.1"}]` {
		t.Errorf("with arguments = %s, %v", got, err)
	}
	if r.Queries() != 2 {
		t.Errorf("the router saw %d queries", r.Queries())
	}
}

func TestQueryErrors(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetQueryError("ShowNeighborsLldp", "", "UnconfiguredSubsystem", "LLDP is not configured")
	r.SetQueryError("ShowLacpNeighborsBonding", "", "DataUnavailable", "no bond")
	for _, tc := range []struct {
		query        string
		unconfigured bool
	}{{"ShowNeighborsLldp", true}, {"ShowLacpNeighborsBonding", false}} {
		_, err := c.Query(context.Background(), tc.query, "")
		var qe *vyosapi.QueryError
		if !errors.As(err, &qe) {
			t.Fatalf("%s: err = %v, want a QueryError", tc.query, err)
		}
		if qe.Unconfigured != tc.unconfigured || qe.Query != tc.query || qe.Message == "" || !strings.Contains(err.Error(), tc.query) {
			t.Errorf("%s: %+v", tc.query, qe)
		}
	}

	// A query the router does not have.
	_, err := c.Query(context.Background(), "ShowNothing", "")
	var e *vyosapi.Error
	if !errors.As(err, &e) || e.Status != 400 || !strings.Contains(e.Message, "ShowNothing") {
		t.Errorf("unknown query: %v", err)
	}
}

func TestQueryWrongKey(t *testing.T) {
	r, _ := setup(t, `{}`)
	r.SetQuery("ShowSummaryInterfaces", "", `[]`)
	const secret = `wrong "key" \ 1234567`
	_, err := vyosapi.New(r.URL, secret, r.Client()).Query(context.Background(), "ShowSummaryInterfaces", "")
	var e *vyosapi.Error
	if !errors.As(err, &e) || e.Status != 401 {
		t.Fatalf("err = %v, want status 401", err)
	}
	if strings.Contains(err.Error(), "1234567") {
		t.Errorf("the key is in the error: %v", err)
	}
}

func TestQueryWithoutGraphQL(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetQuery("ShowSummaryInterfaces", "", `[]`)
	r.SetGraphQL(false)
	_, err := c.Query(context.Background(), "ShowSummaryInterfaces", "")
	var e *vyosapi.Error
	if !errors.As(err, &e) || e.Status != 404 {
		t.Errorf("err = %v, want status 404", err)
	}
}

func TestQueryRouterDown(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetDown(true)
	_, err := c.Query(context.Background(), "ShowSummaryInterfaces", "")
	var e *vyosapi.Error
	var qe *vyosapi.QueryError
	if err == nil || errors.As(err, &e) || errors.As(err, &qe) {
		t.Errorf("err = %v, want a transport error", err)
	}
	if strings.Contains(err.Error(), r.Key) {
		t.Errorf("the key is in the error: %v", err)
	}
}

func TestQueryCancelled(t *testing.T) {
	r, c := setup(t, `{}`)
	r.SetQuery("ShowSummaryInterfaces", "", `[]`)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r.OnQuery = func(string, string) { <-release }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Query(ctx, "ShowSummaryInterfaces", "")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

// A key that is part of the op-mode error's name does not hide it.
func TestQueryUnconfiguredWithKeyInName(t *testing.T) {
	r, _ := setup(t, `{}`)
	r.Key = "Subsystem"
	r.SetQueryError("ShowNeighborsLldp", "", "UnconfiguredSubsystem", "LLDP is not configured")
	_, err := vyosapi.New(r.URL, r.Key, r.Client()).Query(context.Background(), "ShowNeighborsLldp", "")
	var qe *vyosapi.QueryError
	if !errors.As(err, &qe) || !qe.Unconfigured || strings.Contains(err.Error(), r.Key) {
		t.Errorf("err = %v, want an unconfigured service without the key", err)
	}
}
