package vyostest_test

import (
	"context"
	"net"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/vyos-gnmi/vyostest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestGateway(t *testing.T) {
	eth := vyostest.Interface{Name: "eth0", Index: 17, Admin: "up", Oper: "up", Counters: &vyostest.Counters{
		RXBytes: 42324, TXBytes: 56789, RXOverErrors: 2, TXCarrierErrors: 3,
		RXErrors: 11, TXErrors: 13, RXMulticastPackets: 17, TXCollisions: 19,
	}}
	g := vyostest.Start(t, eth)
	if host, _, err := net.SplitHostPort(g.Address); err != nil || host != "127.0.0.1" {
		t.Fatalf("address %q: %v", g.Address, err)
	}
	conn, err := grpc.NewClient(g.Address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, err := gpb.NewGNMIClient(conn).Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Prefix: &gpb.Path{Target: g.Target}, Encoding: gpb.Encoding_PROTO, Mode: gpb.SubscriptionList_STREAM,
		Subscription: []*gpb.Subscription{{Path: gnmitest.Path("/interfaces-oper/interface"), Mode: gpb.SubscriptionMode_ON_CHANGE}},
	}}}); err != nil {
		t.Fatal(err)
	}
	values := map[string]uint64{}
	for {
		resp, err := s.Recv()
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range resp.GetUpdate().GetUpdate() {
			elems := u.Path.Elem
			values[elems[len(elems)-1].Name] = u.Val.GetUintVal()
		}
		if resp.GetSyncResponse() {
			for leaf, want := range map[string]uint64{
				"if-index": 17, "rx-bytes": 42324, "tx-bytes": 56789, "rx-over-errors": 2, "tx-carrier-errors": 3,
				"rx-errors": 11, "tx-errors": 13, "rx-multicast-packets": 17, "tx-collisions": 19,
			} {
				if values[leaf] != want {
					t.Fatalf("at sync: %s want %d, got %v", leaf, want, values)
				}
			}
			eth.Counters.RXBytes++
			g.SetInterfaces(eth)
		}
		if values["rx-bytes"] == 42325 {
			return
		}
	}
}
