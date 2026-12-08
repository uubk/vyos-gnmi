package gnoi

import (
	"net/netip"
	"regexp"

	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The probes of the router's API: a ping of 1 to 10 packets, 5 when none
// is asked for, and mtr's report of one probe per hop, by ICMP, up to
// mtr's TTL of 30.
const (
	pingCount     = 5
	pingMaxCount  = 10
	tracerouteTTL = 30
)

var (
	// hostnameRE is a host name. The router passes it on the command line
	// of ping.py, which takes words starting with "-" for itself.
	hostnameRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	// vrfRE is the name of a VRF as VyOS takes it. ping.py of VyOS
	// 2026.11.26-0016-rolling runs it in a shell unchecked.
	vrfRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,15}$`)
)

// Ping pings a destination from the router. The router answers when it is
// done; the replies are sent then, each as a response, and the summary
// after them. Of the options only count and network_instance are taken:
// the router's API has no others.
func (y *system) Ping(req *spb.PingRequest, stream spb.System_PingServer) error {
	router := y.s.router
	host, vrf, err := located(req.GetDestination(), req.GetL3Protocol(), req.GetNetworkInstance())
	if err != nil {
		return err
	}
	count := req.GetCount()
	switch {
	case count < 0 || count > pingMaxCount:
		return status.Errorf(codes.InvalidArgument, "a count of %d; the router pings 1 to %d times", count, pingMaxCount)
	case req.GetSource() != "" || req.GetInterval() != 0 || req.GetWait() != 0 || req.GetSize() != 0 || req.GetDoNotFragment():
		return status.Error(codes.InvalidArgument, "the router's API takes no source, interval, wait, size or do_not_fragment for a ping")
	}
	if count == 0 {
		count = pingCount
	}
	p, err := router.Ping(stream.Context(), host, int(count), vrf)
	if err != nil {
		return err
	}
	for _, r := range p.Replies {
		if err := stream.Send(&spb.PingResponse{Source: r.Source, Time: r.Time.Nanoseconds(), Bytes: int32(r.Bytes), Sequence: int32(r.Sequence), Ttl: int32(r.TTL)}); err != nil { //nolint:gosec // as iputils prints them
			return err
		}
	}
	return stream.Send(&spb.PingResponse{
		Source: host, Sent: int32(p.Sent), Received: int32(p.Received), //nolint:gosec // at most pingMaxCount
		MinTime: p.Min.Nanoseconds(), AvgTime: p.Avg.Nanoseconds(), MaxTime: p.Max.Nanoseconds(), StdDev: p.StdDev.Nanoseconds(),
	})
}

// Traceroute traces the route from the router to a destination. The
// router answers when it is done; the destination is sent then, and a
// response for each hop after it. The router names a hop by name when it
// resolves one, without its address. Of the options only
// network_instance is taken, and the TTLs and protocol mtr has.
func (y *system) Traceroute(req *spb.TracerouteRequest, stream spb.System_TracerouteServer) error {
	router := y.s.router
	host, vrf, err := located(req.GetDestination(), req.GetL3Protocol(), req.GetNetworkInstance())
	if err != nil {
		return err
	}
	switch {
	case req.GetInitialTtl() > 1 || req.GetMaxTtl() != 0 && req.GetMaxTtl() != tracerouteTTL:
		return status.Errorf(codes.InvalidArgument, "the router traces TTLs 1 to %d", tracerouteTTL)
	case req.GetL4Protocol() != spb.TracerouteRequest_ICMP:
		return status.Errorf(codes.InvalidArgument, "the router traces by ICMP, not %v", req.GetL4Protocol())
	case req.GetSource() != "" || req.GetWait() != 0 || req.GetDoNotFragment():
		return status.Error(codes.InvalidArgument, "the router's API takes no source, wait or do_not_fragment for a traceroute")
	}
	tr, err := router.Traceroute(stream.Context(), host, vrf)
	if err != nil {
		return err
	}
	first := &spb.TracerouteResponse{Hops: tracerouteTTL, PacketSize: int32(tr.PacketSize)} //nolint:gosec // as mtr prints it
	first.DestinationAddress, first.DestinationName = named(tr.Destination)
	if err := stream.Send(first); err != nil {
		return err
	}
	for _, h := range tr.Hops {
		r := &spb.TracerouteResponse{Hop: int32(h.TTL), State: spb.TracerouteResponse_NONE} //nolint:gosec // at most tracerouteTTL
		if !h.Lost {
			r.State, r.Rtt = spb.TracerouteResponse_DEFAULT, h.RTT.Nanoseconds()
			r.Address, r.Name = named(h.Host)
		}
		if err := stream.Send(r); err != nil {
			return err
		}
	}
	return nil
}

// located checks the destination of a probe, which is an address or a
// name, and its VRF. The router resolves a name to IPv4 only.
func located(dest string, l3 tpb.L3Protocol, vrf string) (host, vrfName string, err error) {
	if vrf != "" && !vrfRE.MatchString(vrf) {
		return "", "", status.Errorf(codes.InvalidArgument, "%q is no VRF name", vrf)
	}
	addr, perr := netip.ParseAddr(dest)
	switch {
	case perr == nil && (l3 == tpb.L3Protocol_IPV4 && !addr.Is4() || l3 == tpb.L3Protocol_IPV6 && !addr.Is6()):
		return "", "", status.Errorf(codes.InvalidArgument, "%s is no %v address", dest, l3)
	case perr == nil:
		return dest, vrf, nil
	case !hostnameRE.MatchString(dest):
		return "", "", status.Errorf(codes.InvalidArgument, "the destination %q is no address or host name", dest)
	case l3 == tpb.L3Protocol_IPV6:
		return "", "", status.Error(codes.InvalidArgument, "the router resolves a name to IPv4 only: give an IPv6 address")
	}
	return dest, vrf, nil
}

// named is host as an address, or else as a name.
func named(host string) (addr, name string) {
	if _, err := netip.ParseAddr(host); err == nil {
		return host, ""
	}
	return "", host
}
