// Package gateway is the vyos-gnmi command: it serves the configuration and
// the operational state of VyOS routers over gNMI, each a target.
package gateway

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/gnmi"
	"github.com/uubk/gnxi-kit/gnoi"
	"github.com/uubk/gnxi-kit/gnsi"
	"github.com/uubk/gnxi-kit/metrics"
	data "github.com/uubk/gnxi-kit/tree"
	"github.com/uubk/vyos-gnmi/device"
	"github.com/uubk/vyos-gnmi/internal/routercred"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

const (
	// shutdownGrace is how long open calls may run on after a stop signal.
	// STREAM subscriptions never end on their own and are cut after it.
	shutdownGrace = 2 * time.Second
	// dialTimeout bounds a connection to the router. It is well below the
	// least time a state poll is given (30 s), so that a router that takes
	// no connection fails with the dial, a fault of the router as a whole,
	// and not with the poll's end.
	dialTimeout = 10 * time.Second
)

// Main runs the command until SIGINT or SIGTERM. Logs go to stderr.
func Main(args []string, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, args, stderr, nil)
}

// Run runs the command until ctx is done. ready, when not nil, is called
// once the gateway serves: with the address gNMI is served on, and with that
// of the metrics where -metrics-listen names one, nil otherwise.
func Run(ctx context.Context, args []string, stderr io.Writer, ready func(gNMI, metrics net.Addr)) error {
	o, err := parseFlags(ctx, args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	loaded, err := o.places.Load(ctx, o.at, log, time.Now)
	if err != nil {
		return err
	}
	serverTLS := loaded.TLS.Config
	var routers *routerSet
	var acc access
	var account func(context.Context, auth.Call)
	creds, err := routercred.New(ctx, o.at.Settings, log, func(ctx context.Context) (routercred.Held, error) {
		r, _, err := routers.called(ctx, acc.gate)
		if err != nil {
			return routercred.Held{}, err
		}
		ending, release, err := r.dev.hold()
		if err != nil {
			return routercred.Held{}, err
		}
		return routercred.Held{Name: r.Name, Router: r.dev.Device, Ending: ending, Release: release}, nil
	})
	if err != nil {
		return err
	}
	opts := gnsi.Options{Settings: o.at.Settings, Secrets: o.at.Secrets, Log: log, Credentialz: creds}
	if !o.places.Insecure {
		opts.TLS = &loaded.TLS
	}
	security, err := gnsi.New(ctx, opts)
	if err != nil {
		return err
	}
	account = func(ctx context.Context, c auth.Call) {
		// A Set of the gateway's own model carries the routers' API keys.
		if r, ok := c.Request.(*gpb.SetRequest); ok && r.GetPrefix().GetTarget() == "" {
			c.Request = nil
		}
		security.Account(ctx, c)
	}
	if serverTLS != nil {
		serverTLS = security.ServerTLS()
	}
	acc = newAccess(o, loaded, log, serverTLS, account)
	security.Bind(acc.gate)
	s := vyos.Pinned()
	routers, err = newRouterSet(o, s, log)
	if err != nil {
		return err
	}
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.places.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	var metricsLis net.Listener
	if o.metricsListen != "" {
		if metricsLis, err = (&net.ListenConfig{}).Listen(ctx, "tcp", o.metricsListen); err != nil {
			lis.Close()
			return fmt.Errorf("-%s: %w", metrics.FlagListen, err)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var reading sync.WaitGroup
	routers.run(ctx)
	if acc.store != nil {
		reading.Go(func() { acc.store.Watch(ctx, credentialsPoll) })
	}
	if metricsLis != nil {
		reading.Go(func() {
			_ = metrics.Serve(ctx, metricsLis, metrics.Handler(routers.registry, routers.targetStatuses), log)
		})
		log.Info("serving metrics", "address", metricsLis.Addr().String())
	}
	// The calls are counted before the gate, so that a call it refuses counts too.
	calls := metrics.NewCalls(routers.registry, metricsPrefix, metrics.Build{}, routers.served)
	srv := grpc.NewServer(grpc.Creds(acc.creds),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}),
		grpc.ChainUnaryInterceptor(calls.Unary, acc.gate.Unary()), grpc.ChainStreamInterceptor(calls.Stream, acc.gate.Stream()))
	mux := &fleetMux{Mux: gnmi.NewFleetMux(func(ctx context.Context, name string) (gpb.GNMIServer, context.Context, error) {
		s, life, err := routers.server(ctx, acc.gate, name)
		if err != nil || name == "" {
			return s, life, err
		}
		return deviceServer{s}, life, nil
	}, routers.models), f: routers}
	gpb.RegisterGNMIServer(srv, mux)
	services := gnoi.New(func(ctx context.Context, _ string) (gnoi.Backend, context.Context, error) {
		method, _ := grpc.Method(ctx)
		if method == spb.System_Time_FullMethodName || method == ospb.OS_Install_FullMethodName {
			return gnoi.Backend{}, context.Background(), nil
		}
		r, life, err := routers.called(ctx, acc.gate)
		if err != nil {
			return gnoi.Backend{}, nil, err
		}
		return r.gnoi, life, nil
	})
	spb.RegisterSystemServer(srv, services)
	ospb.RegisterOSServer(srv, services)
	security.Register(srv)

	done := make(chan error, 1)
	go func() { done <- srv.Serve(lis) }()
	acc.warn(o, log)
	routers.warn(o.targets.inForce)
	log.Info("serving gNMI", "address", lis.Addr().String(), "targets", len(routers.targets.inForce), "vyos", s.Pin.Version)
	if ready != nil {
		ready(lis.Addr(), addrOf(metricsLis))
	}

	select {
	case err = <-done:
	case <-ctx.Done():
		log.Info("stopping")
		routers.refuse(errStopping)
		stop(srv)
		err = <-done
	}
	// A change sent to a router runs to its end first; one not sent yet
	// ended with refuse. The wait is bounded by the device's change timeout
	// (the guard window, 5 minutes without guard) for the send, a minute
	// for the read after it, and vyosapi's request timeout for each of the
	// confirm and the save; KNOWN_ISSUES.md has the sums.
	routers.drain(errStopping)
	cancel()
	reading.Wait()
	routers.wait()
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

type deviceServer struct{ *gnmi.Server }

// Only PROTO uses telemetry selection. JSON keeps the ordinary path resolver.
func (s deviceServer) Get(ctx context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) {
	if req.GetEncoding() == gpb.Encoding_PROTO {
		return s.TelemetryGet(ctx, req)
	}
	return s.Server.Get(ctx, req)
}

func (s deviceServer) Subscribe(stream gpb.GNMI_SubscribeServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	replay := &subscriptionStream{GNMI_SubscribeServer: stream, first: first}
	if first.GetSubscribe().GetEncoding() == gpb.Encoding_PROTO {
		return s.TelemetrySubscribe(replay, nil)
	}
	return s.Server.Subscribe(replay)
}

type subscriptionStream struct {
	gpb.GNMI_SubscribeServer
	first *gpb.SubscribeRequest
}

func (s *subscriptionStream) Recv() (*gpb.SubscribeRequest, error) {
	if first := s.first; first != nil {
		s.first = nil
		return first, nil
	}
	return s.GNMI_SubscribeServer.Recv()
}

// fleetMux is the gNMI service of the gateway: the kit's Mux over its
// targets, whose Capabilities names the models the targets in force serve.
type fleetMux struct {
	*gnmi.Mux[gpb.GNMIServer]
	f *routerSet
}

func (m *fleetMux) Capabilities(ctx context.Context, req *gpb.CapabilityRequest) (*gpb.CapabilityResponse, error) {
	resp, err := m.Mux.Capabilities(ctx, req)
	if err != nil {
		return nil, err
	}
	m.f.mu.RLock()
	models := slices.Clone(m.f.models)
	m.f.mu.RUnlock()
	resp.SupportedModels = make([]*gpb.ModelData, len(models))
	resp.SupportedEncodings = append(resp.SupportedEncodings, gpb.Encoding_PROTO)
	for i, name := range models {
		resp.SupportedModels[i] = &gpb.ModelData{Name: name}
	}
	return resp, nil
}

// addrOf is the address of lis, nil for none.
func addrOf(lis net.Listener) net.Addr {
	if lis == nil {
		return nil
	}
	return lis.Addr()
}

// errStopping answers a change that is not sent because the command stops.
var errStopping = status.Error(codes.Unavailable, "the gateway is stopping: the change is not made")

// tracked is the device with its changes in progress counted, so that the
// command, or the change of the targets that removes the router, ends
// after them. Once refused, a change that has not been sent to the router
// is refused.
type tracked struct {
	*device.Device
	// changed is told of the error of each change the router was asked
	// for, nil when it holds; nil for no one.
	changed func(error)

	mu sync.Mutex
	// stopping ends, with the refusal as its cause, when the device stops
	// taking changes; it is ended under mu.
	stopping context.Context
	stop     context.CancelCauseFunc
	// changes counts the changes in progress; it is added to under mu.
	changes sync.WaitGroup
}

func track(d *device.Device, changed func(error)) *tracked {
	stopping, stop := context.WithCancelCause(context.Background())
	return &tracked{Device: d, changed: changed, stopping: stopping, stop: stop}
}

func (t *tracked) Change(ctx context.Context, edit func(*data.Node) (*data.Node, error)) (snap *data.Snapshot, err error) {
	// The device's own error is what is told: a change not asked of the
	// router because the device stopped taking them is not counted.
	err = t.during(ctx, func(ctx context.Context) (err error) {
		snap, err = t.Device.Change(ctx, edit)
		if t.changed != nil {
			t.changed(err)
		}
		return err
	})
	return snap, err
}

func (t *tracked) Install(ctx context.Context, url, version string, activate bool) (name string, err error) {
	err = t.during(ctx, func(ctx context.Context) error {
		name, err = t.Device.Install(ctx, url, version, activate)
		return err
	})
	return name, err
}

func (t *tracked) Activate(ctx context.Context, name string, noReboot bool) error {
	return t.during(ctx, func(ctx context.Context) error { return t.Device.Activate(ctx, name, noReboot) })
}

func (t *tracked) Reboot(ctx context.Context, delay time.Duration, force bool) error {
	return t.during(ctx, func(ctx context.Context) error { return t.Device.Reboot(ctx, delay, force) })
}

// during runs f as work on the router in progress. Waiting for the turn
// and the reads before the router is asked end when the device is
// refused; what the router was asked runs to its end.
func (t *tracked) during(ctx context.Context, f func(context.Context) error) error {
	if !t.begin() {
		return context.Cause(t.stopping)
	}
	defer t.changes.Done()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(t.stopping, func() { cancel(context.Cause(t.stopping)) })()
	err := f(ctx)
	if refused := context.Cause(t.stopping); err != nil && refused != nil && errors.Is(context.Cause(ctx), refused) && status.Code(err) == codes.Canceled {
		return refused
	}
	return err
}

// hold counts a Rotate of Credentialz as work in progress until release;
// ending ends when the device is refused. The Rotate changes the device
// itself, not refused, so that it puts back what it changed before the
// router stops.
func (t *tracked) hold() (ending context.Context, release func(), err error) {
	if !t.begin() {
		return nil, nil, context.Cause(t.stopping)
	}
	return t.stopping, sync.OnceFunc(t.changes.Done), nil
}

func (t *tracked) begin() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopping.Err() != nil {
		return false
	}
	t.changes.Add(1)
	return true
}

// refuse makes every change that is not sent from now on fail with why, a
// gRPC status; the first refusal holds.
func (t *tracked) refuse(why error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stop(why)
}

// drain refuses new changes with why and waits for those in progress.
func (t *tracked) drain(why error) {
	t.refuse(why)
	t.changes.Wait()
}

// stop lets open calls finish for shutdownGrace, then closes the rest. A
// Set cut off this way still runs to its end on the router.
func stop(srv *grpc.Server) {
	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		srv.Stop()
	}
}
