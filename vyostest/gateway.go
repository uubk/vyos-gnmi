// Package vyostest runs a loopback gNMI gateway with simulated interface state.
package vyostest

import (
	"context"
	"io"
	"net"
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/gnmitest"
	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/internal/gateway"
	"github.com/uubk/vyos-gnmi/v2/internal/targettest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	"github.com/uubk/vyos-gnmi/v2/schema"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type Gateway struct {
	Address, Target string
	Credentials     credentials.TransportCredentials
	router          *vyosfake.Router
}

type Interface struct {
	Name, Admin, Oper string
	Index             uint32
	Counters          *Counters // nil for an interface without counters
}

type Counters struct {
	RXBytes         uint64 `json:"rx_bytes"`
	TXBytes         uint64 `json:"tx_bytes"`
	RXPackets       uint64 `json:"rx_packets"`
	TXPackets       uint64 `json:"tx_packets"`
	RXDropped       uint64 `json:"rx_dropped"`
	TXDropped       uint64 `json:"tx_dropped"`
	RXOverErrors    uint64 `json:"rx_over_errors"`
	TXCarrierErrors uint64 `json:"tx_carrier_errors"`

	// Raw kernel totals are not part of ShowCountersInterfaces.
	RXErrors, TXErrors, RXMulticastPackets, TXCollisions uint64 `json:"-"`
}

// Start serves gNMI over TLS without client authentication until the test ends.
func Start(t *testing.T, interfaces ...Interface) *Gateway {
	t.Helper()
	r := vyosfake.New(t, schema.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	g := &Gateway{Target: "r1", router: r}
	g.SetInterfaces(interfaces...)
	secrets := t.TempDir()
	settings := targettest.Settings(t, secrets, targettest.Router{
		Name: g.Target, URL: r.URL, Key: r.Key, Members: targettest.Shared("state-poll", "1s"),
	})
	tlsDir, creds := targettest.NewTLS(t)
	g.Credentials = creds
	args := []string{"-listen", "127.0.0.1:0", "-tls", tlsDir, "-settings", settings, "-secrets", secrets}
	server := gnmitest.Run(t, func(ctx context.Context, log io.Writer, ready func(net.Addr)) error {
		return gateway.Run(ctx, args, log, func(a, _ net.Addr) { ready(a) })
	}, append(targettest.Target(g.Target), grpc.WithTransportCredentials(creds))...)
	testkit.Eventually(t, "interface state", func() bool {
		_, err := server.Client.Get(t.Context(), &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path("/interfaces-oper")}})
		return err == nil
	})
	g.Address = server.Conn.Target()
	return g
}

// SetInterfaces replaces the snapshot for the next one-second poll.
func (g *Gateway) SetInterfaces(interfaces ...Interface) {
	summary, counters, kernel := []any{}, []any{}, []any{}
	for _, i := range interfaces {
		summary = append(summary, map[string]any{"ifname": i.Name, "admin_state": i.Admin, "oper_state": i.Oper})
		row := map[string]any{"ifname": i.Name}
		if i.Index != 0 {
			row["ifindex"] = i.Index
		}
		if c := i.Counters; c != nil {
			row["stats64"] = map[string]map[string]uint64{
				"rx": {"errors": c.RXErrors, "multicast": c.RXMulticastPackets},
				"tx": {"errors": c.TXErrors, "collisions": c.TXCollisions},
			}
			counters = append(counters, struct {
				Name string `json:"ifname"`
				*Counters
			}{i.Name, c})
		}
		kernel = append(kernel, row)
	}
	g.router.SetResults(map[string]any{"ShowSummaryInterfaces": summary, "ShowCountersInterfaces": counters, "ShowKernelInterfaces": kernel})
}
