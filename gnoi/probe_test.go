package gnoi_test

import (
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

// received reads the responses of a stream until it ends.
func received[T any](recv func() (T, error)) ([]T, error) {
	var got []T
	for {
		r, err := recv()
		if errors.Is(err, io.EOF) {
			return got, nil
		}
		if err != nil {
			return got, err
		}
		got = append(got, r)
	}
}

func TestPing(t *testing.T) {
	pinged := &vyosapi.Pinged{
		Replies: []vyosapi.PingReply{{Source: "192.0.2.1", Bytes: 64, Sequence: 1, TTL: 63, Time: 500 * time.Microsecond}},
		Sent:    2, Received: 1, Min: time.Millisecond, Avg: 2 * time.Millisecond, Max: 3 * time.Millisecond,
	}
	for _, c := range []struct {
		name string
		req  *spb.PingRequest
		err  error
		code codes.Code
		call string
	}{
		{name: "defaults", req: &spb.PingRequest{Destination: "192.0.2.1"}, call: "ping 192.0.2.1 5 "},
		{name: "count and VRF", req: &spb.PingRequest{Destination: "host.example", Count: 10, NetworkInstance: "mgmt"}, call: "ping host.example 10 mgmt"},
		{name: "IPv6", req: &spb.PingRequest{Destination: "2001:db8::1", L3Protocol: tpb.L3Protocol_IPV6}, call: "ping 2001:db8::1 5 "},
		{name: "the router refuses", req: &spb.PingRequest{Destination: "192.0.2.1"}, err: status.Error(codes.InvalidArgument, "no"),
			code: codes.InvalidArgument, call: "ping 192.0.2.1 5 "},
		{name: "count above 10", req: &spb.PingRequest{Destination: "192.0.2.1", Count: 11}, code: codes.InvalidArgument},
		{name: "count of -1", req: &spb.PingRequest{Destination: "192.0.2.1", Count: -1}, code: codes.InvalidArgument},
		{name: "size", req: &spb.PingRequest{Destination: "192.0.2.1", Size: 1400}, code: codes.InvalidArgument},
		{name: "source", req: &spb.PingRequest{Destination: "192.0.2.1", Source: "192.0.2.2"}, code: codes.InvalidArgument},
		{name: "an option for a destination", req: &spb.PingRequest{Destination: "-f"}, code: codes.InvalidArgument},
		{name: "words", req: &spb.PingRequest{Destination: "a b"}, code: codes.InvalidArgument},
		{name: "a VRF to a shell", req: &spb.PingRequest{Destination: "192.0.2.1", NetworkInstance: "x;reboot"}, code: codes.InvalidArgument},
		{name: "IPv4 address as IPv6", req: &spb.PingRequest{Destination: "192.0.2.1", L3Protocol: tpb.L3Protocol_IPV6}, code: codes.InvalidArgument},
		{name: "name as IPv6", req: &spb.PingRequest{Destination: "host.example", L3Protocol: tpb.L3Protocol_IPV6}, code: codes.InvalidArgument},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &router{err: c.err, pinged: pinged}
			stream, err := spb.NewSystemClient(serve(t, r)).Ping(t.Context(), c.req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := received(stream.Recv)
			if status.Code(err) != c.code {
				t.Fatalf("err = %v, want %v", err, c.code)
			}
			if c.call == "" && len(r.calls) > 0 || c.call != "" && !slices.Equal(r.calls, []string{c.call}) {
				t.Errorf("the router was asked %q, want %q", r.calls, c.call)
			}
			if err != nil {
				return
			}
			if len(got) != 2 {
				t.Fatalf("%d responses, want a reply and the summary: %v", len(got), got)
			}
			if reply := got[0]; reply.GetSource() != "192.0.2.1" || reply.GetTime() != int64(500*time.Microsecond) || reply.GetTtl() != 63 || reply.GetSequence() != 1 || reply.GetBytes() != 64 {
				t.Errorf("reply %v", reply)
			}
			if sum := got[1]; sum.GetSent() != 2 || sum.GetReceived() != 1 || sum.GetMinTime() != int64(time.Millisecond) || sum.GetMaxTime() != int64(3*time.Millisecond) {
				t.Errorf("summary %v", sum)
			}
		})
	}
}

func TestTraceroute(t *testing.T) {
	traced := &vyosapi.Traced{Destination: "192.0.2.9", PacketSize: 64, Hops: []vyosapi.Hop{
		{TTL: 1, Host: "10.0.0.1", RTT: time.Millisecond},
		{TTL: 2, Lost: true},
		{TTL: 3, Host: "core.example", RTT: 2 * time.Millisecond},
	}}
	for _, c := range []struct {
		name string
		req  *spb.TracerouteRequest
		code codes.Code
		call string
	}{
		{name: "defaults", req: &spb.TracerouteRequest{Destination: "192.0.2.9"}, call: "traceroute 192.0.2.9 "},
		{name: "VRF and mtr's TTLs", req: &spb.TracerouteRequest{Destination: "192.0.2.9", NetworkInstance: "mgmt", InitialTtl: 1, MaxTtl: 30}, call: "traceroute 192.0.2.9 mgmt"},
		{name: "first TTL", req: &spb.TracerouteRequest{Destination: "192.0.2.9", InitialTtl: 2}, code: codes.InvalidArgument},
		{name: "max TTL", req: &spb.TracerouteRequest{Destination: "192.0.2.9", MaxTtl: 10}, code: codes.InvalidArgument},
		{name: "UDP", req: &spb.TracerouteRequest{Destination: "192.0.2.9", L4Protocol: spb.TracerouteRequest_UDP}, code: codes.InvalidArgument},
		{name: "wait", req: &spb.TracerouteRequest{Destination: "192.0.2.9", Wait: int64(time.Second)}, code: codes.InvalidArgument},
		{name: "an option for a destination", req: &spb.TracerouteRequest{Destination: "--vrf"}, code: codes.InvalidArgument},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &router{traced: traced}
			stream, err := spb.NewSystemClient(serve(t, r)).Traceroute(t.Context(), c.req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := received(stream.Recv)
			if status.Code(err) != c.code {
				t.Fatalf("err = %v, want %v", err, c.code)
			}
			if c.call == "" && len(r.calls) > 0 || c.call != "" && !slices.Equal(r.calls, []string{c.call}) {
				t.Errorf("the router was asked %q, want %q", r.calls, c.call)
			}
			if err != nil {
				return
			}
			if len(got) != 4 {
				t.Fatalf("%d responses, want the destination and 3 hops: %v", len(got), got)
			}
			if d := got[0]; d.GetDestinationAddress() != "192.0.2.9" || d.GetHops() != 30 || d.GetPacketSize() != 64 {
				t.Errorf("destination %v", d)
			}
			if h := got[1]; h.GetHop() != 1 || h.GetAddress() != "10.0.0.1" || h.GetRtt() != int64(time.Millisecond) || h.GetState() != spb.TracerouteResponse_DEFAULT {
				t.Errorf("hop 1 %v", h)
			}
			if h := got[2]; h.GetHop() != 2 || h.GetAddress() != "" || h.GetState() != spb.TracerouteResponse_NONE {
				t.Errorf("hop 2 %v", h)
			}
			if h := got[3]; h.GetHop() != 3 || h.GetName() != "core.example" || h.GetAddress() != "" {
				t.Errorf("hop 3 %v", h)
			}
		})
	}
}
