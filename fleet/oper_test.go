package fleet_test

import (
	"testing"
	"time"

	data "github.com/uubk/gnxi-kit/v2/tree"
	"github.com/uubk/vyos-gnmi/v2/device"
	"github.com/uubk/vyos-gnmi/v2/fleet"
)

func TestStateTree(t *testing.T) {
	since := time.Date(2026, 12, 7, 14, 0, 0, 123456789, time.UTC)
	read := since.Add(time.Second)
	cases := []struct {
		name   string
		status fleet.Status
		want   string
	}{
		{
			name: "loaded",
			status: fleet.Status{Name: "up", ConfigTime: read, Status: device.Status{
				Reachable: true, Since: since, Error: "stale", Version: "v1", ReadFailures: 7, PendingUntil: time.Unix(1800000000, 0),
			}},
			want: `{"target":[{"name":"up","reachable":true,"since":"2026-12-07T14:00:00.123456789Z","software-version":"v1","config-time":"2026-12-07T14:00:01.123456789Z","read-failures":7,"pending-until":1800000000}]}`,
		},
		{
			name: "read failing",
			status: fleet.Status{Name: "down", Status: device.Status{
				Since: since, Error: "dial failed", ReadFailures: 1,
			}},
			want: `{"target":[{"name":"down","reachable":false,"since":"2026-12-07T14:00:00.123456789Z","error":"dial failed","read-failures":1}]}`,
		},
		{
			name:   "not read yet",
			status: fleet.Status{Name: "new"},
			want:   `{"target":[{"name":"new","read-failures":0}]}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree, err := fleet.StateTree([]fleet.Status{c.status})
			if err != nil {
				t.Fatal(err)
			}
			if got := string(data.JSON(tree, false)); got != c.want {
				t.Errorf("state = %s, want %s", got, c.want)
			}
		})
	}
}
