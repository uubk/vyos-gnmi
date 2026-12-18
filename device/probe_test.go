package device_test

import (
	"context"
	"slices"
	"testing"

	"google.golang.org/grpc/codes"

	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
)

const unanswered = `PING 192.0.2.99 (192.0.2.99) 56(84) bytes of data.

--- 192.0.2.99 ping statistics ---
2 packets transmitted, 0 received, 100% packet loss, time 1010ms
`

func TestPing(t *testing.T) {
	ctx := context.Background()
	r := start(t, pinnedVersion, `{}`, options(), func(r *vyosfake.Router) {
		r.SetPing("192.0.2.99", unanswered)
		r.SetPing("192.0.2.1", "64 bytes from 192.0.2.1: icmp_seq=1 ttl=64 time=0.4 ms\n1 packets transmitted, 1 received, 0% packet loss, time 0ms\n")
		r.SetTraceroute("192.0.2.1", `{'report': {'mtr': {'dst': '192.0.2.1', 'psize': '64'}, 'hubs': [{'count': 1, 'host': '192.0.2.1', 'Loss%': 0.0, 'Last': 0.4}]}}`)
	})
	if p, err := r.dev.Ping(ctx, "192.0.2.99", 2, ""); err != nil || p.Sent != 2 || p.Received != 0 {
		t.Errorf("a ping nobody answers: %+v %v", p, err)
	}
	if p, err := r.dev.Ping(ctx, "192.0.2.1", 1, "mgmt"); err != nil || p.Received != 1 || len(p.Replies) != 1 {
		t.Errorf("a ping in a VRF: %+v %v", p, err)
	}
	if _, err := r.dev.Ping(ctx, "unknown.example", 1, ""); code(err) != codes.InvalidArgument {
		t.Errorf("a ping of an unknown host: %v", err)
	}
	if tr, err := r.dev.Traceroute(ctx, "192.0.2.1", ""); err != nil || len(tr.Hops) != 1 {
		t.Errorf("traceroute: %+v %v", tr, err)
	}
	want := []string{"ping 192.0.2.99 count 2", "ping 192.0.2.1 count 1 vrf mgmt", "ping unknown.example count 1", "traceroute 192.0.2.1"}
	if got := r.router.Probes(); !slices.Equal(got, want) {
		t.Errorf("the router was asked %q, want %q", got, want)
	}
}
