// Package targettest has helpers for tests of a gateway of several
// targets: its settings and secrets, and connections that name a target.
package targettest

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/store"
	"github.com/uubk/vyos-gnmi/v2/fleet"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

// Router is a router of a targets file, whose certificate is not verified.
type Router struct {
	Name, URL, Key string
	// Members are what the targets file states for the router alone, and
	// no other; nil for none.
	Members Members
}

// Members are what a targets file states of routers by name: of the defaults
// for those that state none of their own, or of one router. A value is as
// JSON gives it: "2s", 100 or true.
type Members map[string]any

// Shared is Members of names and their values, each: Shared("reread", "2s", "save", false).
func Shared(names ...any) Members {
	m := Members{}
	for i := 0; i+1 < len(names); i += 2 {
		m[names[i].(string)] = names[i+1]
	}
	return m
}

// Names of the files of the gateway's settings and secrets.
const (
	TargetsFile  = "gateway.json"
	APIKeyPrefix = "api-key."
)

// Settings writes the targets file of routers to a new settings directory,
// which it returns, and their API keys to the directory secrets.
func Settings(t testing.TB, secrets string, routers ...Router) string {
	t.Helper()
	settings := t.TempDir()
	WriteSettings(t, settings, secrets, nil, routers...)
	return settings
}

// WriteSettings writes to the directory settings the targets file of routers,
// which take the members of shared where they state none of their own, and
// their API keys to the directory secrets.
func WriteSettings(t testing.TB, settings, secrets string, shared Members, routers ...Router) {
	t.Helper()
	gateway := map[string]any{}
	if len(shared) > 0 {
		gateway["defaults"] = shared
	}
	var targets []any
	for _, r := range routers {
		e := map[string]any{"name": r.Name, "address": r.URL, "tls-insecure": true}
		for name, value := range r.Members {
			e[name] = value
		}
		targets = append(targets, e)
		write(t, filepath.Join(secrets, APIKeyPrefix+r.Name), r.Key)
	}
	gateway["target"] = targets
	raw, err := json.Marshal(map[string]any{"gateway": gateway})
	if err != nil {
		t.Fatal(err)
	}
	// The file is one the gateway takes; an error names a member it does not.
	if _, err := fleet.ParseFile(raw); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(settings, TargetsFile), string(raw))
}

func write(t testing.TB, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// NewTLS creates a loopback test identity and the credentials that trust it.
func NewTLS(t testing.TB) (string, credentials.TransportCredentials) {
	t.Helper()
	dir := t.TempDir()
	loc, err := store.OpenTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := access.LoadTLS(t.Context(), loc, access.TLSOptions{Log: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatal(err)
	}
	return dir, TLSCredentials(t, dir)
}

// TLSCredentials trusts the self-signed server certificate in dir.
func TLSCredentials(t testing.TB, dir string) credentials.TransportCredentials {
	t.Helper()
	pem, err := store.Dir(dir).Load(t.Context(), store.TLSCertKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("no certificate in the gateway's TLS certificate file")
	}
	return credentials.NewClientTLSFromCert(roots, "")
}

// Target makes every call of a connection name the target: in the prefix
// of a gNMI request, and in the metadata of every call.
func Target(name string) []grpc.DialOption {
	unary := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(metadata.AppendToOutgoingContext(ctx, auth.TargetKey, name), method, aimed(req, name), reply, cc, opts...)
	}
	stream := func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		s, err := streamer(metadata.AppendToOutgoingContext(ctx, auth.TargetKey, name), desc, cc, method, opts...)
		if err != nil {
			return nil, err
		}
		return &aimedStream{ClientStream: s, target: name}, nil
	}
	return []grpc.DialOption{grpc.WithChainUnaryInterceptor(unary), grpc.WithChainStreamInterceptor(stream)}
}

type aimedStream struct {
	grpc.ClientStream
	target string
}

func (s *aimedStream) SendMsg(m any) error { return s.ClientStream.SendMsg(aimed(m, s.target)) }

// aimed returns a copy of a gNMI request whose prefix names the target,
// unless the request names one; other messages as they are.
func aimed(m any, target string) any {
	var prefix **gpb.Path
	switch r := m.(type) {
	case *gpb.GetRequest:
		r = proto.Clone(r).(*gpb.GetRequest)
		m, prefix = r, &r.Prefix
	case *gpb.SetRequest:
		r = proto.Clone(r).(*gpb.SetRequest)
		m, prefix = r, &r.Prefix
	case *gpb.SubscribeRequest:
		if r.GetSubscribe() == nil {
			return m
		}
		r = proto.Clone(r).(*gpb.SubscribeRequest)
		m, prefix = r, &r.GetSubscribe().Prefix
	default:
		return m
	}
	if *prefix == nil {
		*prefix = &gpb.Path{}
	}
	if (*prefix).Target == "" {
		(*prefix).Target = target
	}
	return m
}
