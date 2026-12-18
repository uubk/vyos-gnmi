package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	kitaccess "github.com/uubk/gnxi-kit/access"
	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/gnxi-kit/testkit"
	"github.com/uubk/vyos-gnmi/internal/targettest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// Secrets of the tests; none may appear in a log or an error.
const (
	tokenRead    = "tok-read-1c9e44b0"
	tokenWrite   = "tok-write-8a03f6d2"
	tokenHashed  = "tok-hashed-55e1a7c9"
	tokenExpired = "tok-expired-2b7d90ee"
	tokenUnknown = "tok-unknown-6f4c1d38"
	passAlice    = "alice-pw-93ab"
	passWrong    = "wrong-pw-17cd"
)

var accessSecrets = []string{tokenRead, tokenWrite, tokenHashed, tokenExpired, tokenUnknown, passAlice, passWrong}

// credentialsFile writes a credentials file with a caller of each kind.
// credentialsFile is a new secrets directory whose credentials are the
// usual lines and lines.
func credentialsFile(t *testing.T, lines ...string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(tokenHashed))
	all := append([]string{
		"# kind name role secret",
		"token telegraf read-only " + tokenRead,
		"token ansible read-write " + tokenWrite,
		"token hashed read-only sha256:" + hex.EncodeToString(sum[:]),
		"token old read-write " + tokenExpired + " expires=2020-01-01T00:00:00Z",
		"password alice read-write " + passAlice,
	}, lines...)
	return secretsWith(t, strings.Join(all, "\n")+"\n")
}

// secretsWith is a new secrets directory whose credentials are text.
func secretsWith(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, kitaccess.CredentialsKey), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// metadataCreds sends its pairs as the metadata of each call.
type metadataCreds map[string]string

func (m metadataCreds) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return m, nil
}

func (metadataCreds) RequireTransportSecurity() bool { return false }

func bearerToken(token string) metadataCreds {
	return metadataCreds{"authorization": "Bearer " + token}
}

func userPassword(user, password string) metadataCreds {
	return metadataCreds{"username": user, "password": password}
}

// client is how a client of a test calls: with a certificate, with
// metadata, with both or with neither.
type client struct {
	name string
	cert *tls.Certificate
	md   metadataCreds
	// want are the codes of Capabilities, Get, a STREAM Subscribe and Set.
	want [4]codes.Code
}

// What a caller gets by its role.
var (
	readWrite = [4]codes.Code{codes.OK, codes.OK, codes.OK, codes.OK}
	readOnly  = [4]codes.Code{codes.OK, codes.OK, codes.OK, codes.PermissionDenied}
	noRole    = [4]codes.Code{codes.PermissionDenied, codes.PermissionDenied, codes.PermissionDenied, codes.PermissionDenied}
	unknown   = [4]codes.Code{codes.Unauthenticated, codes.Unauthenticated, codes.Unauthenticated, codes.Unauthenticated}
	noTLS     = [4]codes.Code{codes.Unavailable, codes.Unavailable, codes.Unavailable, codes.Unavailable}
	rpcNames  = [4]string{"Capabilities", "Get", "Subscribe", "Set"}
)

const hostNamePath = "/vyos/system/host-name"

// calls makes the four calls of gNMI and returns the error of each. The Set
// writes the host name the router holds, which changes nothing.
func calls(t *testing.T, c gpb.GNMIClient) [4]error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var errs [4]error
	_, errs[0] = c.Capabilities(ctx, &gpb.CapabilityRequest{})
	// The router is read within a moment of the start.
	for {
		_, errs[1] = c.Get(ctx, &gpb.GetRequest{Path: []*gpb.Path{gnmitest.Path(hostNamePath)}})
		if !strings.Contains(status.Convert(errs[1]).Message(), "is loaded") || ctx.Err() != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	sub, err := c.Subscribe(ctx)
	if err == nil {
		err = sub.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
			Mode:         gpb.SubscriptionList_STREAM,
			Subscription: []*gpb.Subscription{{Path: gnmitest.Path(hostNamePath)}},
		}}})
	}
	if err == nil || errors.Is(err, io.EOF) {
		// The initial value, then the end of the initial data.
		for range 2 {
			if _, err = sub.Recv(); err != nil {
				break
			}
		}
	}
	errs[2] = err
	_, errs[3] = c.Set(ctx, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path(hostNamePath),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "r1"}}}}})
	return errs
}

// dial returns a client of the gateway at addr that trusts roots, nil for a
// gateway without TLS.
func dial(t *testing.T, addr string, roots *x509.CertPool, c client) gpb.GNMIClient {
	t.Helper()
	creds := insecure.NewCredentials()
	if roots != nil {
		cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		if c.cert != nil {
			cfg.Certificates = []tls.Certificate{*c.cert}
		}
		creds = credentials.NewTLS(cfg)
	}
	opts := append(targettest.Target(testTarget), grpc.WithTransportCredentials(creds))
	if c.md != nil {
		opts = append(opts, grpc.WithPerRPCCredentials(c.md))
	}
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return gpb.NewGNMIClient(conn)
}

// testTarget is the name of the router of a test.
const testTarget = "r1"

// flagValue is the value args give the flag name, "" for none.
func flagValue(args []string, name string) string {
	v := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			v = args[i+1]
		}
	}
	return v
}

// withRouter completes args with the places of router: a secrets
// directory where they name none, which gets the router's API key, and
// settings that name it, with the members of shared in their defaults, where
// they name none or ones without a targets file.
func withRouter(t *testing.T, router *vyosfake.Router, shared targettest.Members, args []string) []string {
	t.Helper()
	secrets := flagValue(args, "-secrets")
	if secrets == "" {
		secrets = t.TempDir()
		args = append([]string{"-secrets", secrets}, args...)
	}
	r := targettest.Router{Name: testTarget, URL: router.URL, Key: router.Key}
	settings := flagValue(args, "-settings")
	if settings == "" {
		settings = t.TempDir()
		args = append([]string{"-settings", settings}, args...)
	}
	if _, err := os.Stat(filepath.Join(settings, targettest.TargetsFile)); err != nil {
		targettest.WriteSettings(t, settings, secrets, shared, r)
	}
	return args
}

// serving runs the gateway against router, which takes neither guard nor
// state, with the arguments until the test ends, and returns the address it
// serves on.
func serving(t *testing.T, router *vyosfake.Router, args []string, log io.Writer) string {
	t.Helper()
	return serve(t, withRouter(t, router, targettest.Shared("guard", "0", "state-poll", "0"), args), log)
}

func serve(t *testing.T, args []string, log io.Writer) string {
	t.Helper()
	args = append([]string{"-listen", "127.0.0.1:0"}, args...)
	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, args, log, func(a, _ net.Addr) { addr <- a }) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case a := <-addr:
		return a.String()
	case err := <-done:
		done <- err // for the cleanup
		t.Fatalf("the gateway does not start: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway does not start")
	}
	return ""
}

// Each way to authenticate alone, both together, and none: who is let in to
// which call, and that no secret is logged or sent back.
func TestAccess(t *testing.T) {
	p := newPKI(t)
	ops, viewer := p.ca.issue(t, "ops", false), p.ca.issue(t, "viewer", false)
	stranger := p.other.issue(t, "ops", false)
	secure, secureCA := []string{"-tls", p.tls}, []string{"-tls", p.tlsCA}
	certs := secretsWith(t, "cert ops read-write\n")
	cases := []struct {
		name    string
		args    []string
		clients []client
		// logged is part of what the gateway logs at its start.
		logged string
	}{
		{
			name: "certificates named in a file",
			args: append([]string{"-client-cert-role", "read-only", "-secrets", certs}, secureCA...),
			clients: []client{
				{name: "a named certificate", cert: &ops, want: readWrite},
				{name: "a certificate of the default role", cert: &viewer, want: readOnly},
				{name: "no certificate", want: unknown},
				// A client sends no certificate of a CA the gateway does not
				// name where none is required.
				{name: "a certificate of another CA", cert: &stranger, want: unknown},
				{name: "a token without a certificate", md: bearerToken(tokenWrite), want: unknown},
				{name: "a token beside a certificate", cert: &ops, md: bearerToken(tokenWrite), want: unknown},
			},
		},
		{
			name: "certificates without a file",
			args: append([]string{"-client-cert-role", "read-write"}, secureCA...),
			clients: []client{
				{name: "a certificate", cert: &viewer, want: readWrite},
				{name: "a certificate and a token nobody asks for", cert: &viewer, md: bearerToken(tokenUnknown), want: readWrite},
				{name: "no certificate", want: noTLS},
				{name: "a certificate of another CA", cert: &stranger, want: noTLS},
			},
		},
		{
			name: "tokens",
			args: append([]string{"-secrets", credentialsFile(t)}, secure...),
			clients: []client{
				{name: "no token", want: unknown},
				{name: "a read-only token", md: bearerToken(tokenRead), want: readOnly},
				{name: "a read-write token", md: bearerToken(tokenWrite), want: readWrite},
				{name: "a token kept as its hash", md: bearerToken(tokenHashed), want: readOnly},
				{name: "an unknown token", md: bearerToken(tokenUnknown), want: unknown},
				{name: "an expired token", md: bearerToken(tokenExpired), want: unknown},
				{name: "a user and password", md: userPassword("alice", passAlice), want: readWrite},
				{name: "a wrong password", md: userPassword("alice", passWrong), want: unknown},
				{name: "a token as a password", md: userPassword("ansible", tokenWrite), want: unknown},
				{name: "a certificate nobody asks for", cert: &ops, want: unknown},
			},
		},
		{
			name: "certificates and tokens",
			args: append([]string{"-secrets", credentialsFile(t, "cert ops read-write")}, secureCA...),
			clients: []client{
				{name: "a named certificate", cert: &ops, want: readWrite},
				{name: "a certificate no line names", cert: &viewer, want: noRole},
				{name: "a token", md: bearerToken(tokenRead), want: readOnly},
				{name: "a token beside a certificate no line names", cert: &viewer, md: bearerToken(tokenWrite), want: readWrite},
				{name: "a read-only token beside a read-write certificate", cert: &ops, md: bearerToken(tokenRead), want: readOnly},
				{name: "an unknown token beside a named certificate", cert: &ops, md: bearerToken(tokenUnknown), want: unknown},
				{name: "neither", want: unknown},
				{name: "a certificate of another CA", cert: &stranger, want: unknown},
				{name: "a token beside a certificate of another CA", cert: &stranger, md: bearerToken(tokenWrite), want: readWrite},
			},
		},
		{
			name: "tokens over certificates that are required",
			args: append([]string{"-client-cert-role", "read-only", "-secrets", credentialsFile(t), "-require-client-cert"}, secureCA...),
			clients: []client{
				{name: "a token without a certificate", md: bearerToken(tokenWrite), want: noTLS},
				{name: "a token beside a certificate of another CA", cert: &stranger, md: bearerToken(tokenWrite), want: noTLS},
				{name: "a token beside a certificate", cert: &viewer, md: bearerToken(tokenWrite), want: readWrite},
				{name: "a certificate alone", cert: &viewer, want: readOnly},
			},
		},
		{
			name: "tokens without TLS",
			args: []string{"-insecure", "-secrets", credentialsFile(t)},
			clients: []client{
				{name: "no token", want: unknown},
				{name: "a read-only token", md: bearerToken(tokenRead), want: readOnly},
				{name: "a user and password", md: userPassword("alice", passAlice), want: readWrite},
			},
			logged: "tokens and passwords cross in clear text",
		},
		{
			name:    "no authentication",
			args:    []string{"-insecure"},
			clients: []client{{name: "anyone", want: readWrite}, {name: "a token nobody asks for", md: bearerToken(tokenUnknown), want: readWrite}},
			logged:  "serving without authentication",
		},
		{
			name:    "TLS without authentication",
			args:    secure,
			clients: []client{{name: "anyone", want: readWrite}},
			logged:  "serving without authentication",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
			var log testkit.Buffer
			addr := serving(t, router, c.args, &log)
			var roots *x509.CertPool
			if c.args[0] != "-insecure" {
				roots = p.ca.pool()
			}
			for _, cl := range c.clients {
				errs := calls(t, dial(t, addr, roots, cl))
				for i, err := range errs {
					if status.Code(err) != cl.want[i] {
						t.Errorf("%s, %s: %v; want %v", cl.name, rpcNames[i], err, cl.want[i])
					}
					for _, s := range accessSecrets {
						if err != nil && strings.Contains(err.Error(), s) {
							t.Errorf("%s, %s: the error holds a secret: %v", cl.name, rpcNames[i], err)
						}
					}
				}
			}
			if !strings.Contains(log.String(), c.logged) {
				t.Errorf("the log lacks %q:\n%s", c.logged, log.String())
			}
			if c.logged == "" && strings.Contains(log.String(), "without authentication") {
				t.Errorf("the log warns of no authentication:\n%s", log.String())
			}
			for _, s := range accessSecrets {
				if strings.Contains(log.String(), s) {
					t.Errorf("the log holds the secret %q", s)
				}
			}
		})
	}
}

// What the gateway refuses to start with.
func TestAccessRefused(t *testing.T) {
	for _, c := range []struct{ args, err string }{
		{"-insecure -settings s -secrets k -client-cert-role root", "the roles are read-only, read-write and admin"},
		// The secrets hold the API keys of the routers and the TLS its key.
		{"-insecure -settings s -secrets configmap:gw", "name a Secret"},
		{"-tls configmap:gw -settings s -secrets k", "name a Secret"},
		{"-insecure", "no routers"},
	} {
		_, err := parseFlags(t.Context(), strings.Fields(c.args), io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("parseFlags(%q) = %v; want %q", c.args, err, c.err)
		}
	}

	p := newPKI(t)
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	for _, c := range []struct {
		name string
		args []string
		err  string
	}{
		{"neither insecure nor TLS", nil, "TLS needs -tls"},
		{"insecure and TLS", []string{"-insecure", "-tls", p.tls}, "-insecure excludes"},
		{"cleartext without insecure", []string{"-tls", p.tls, "-allow-cleartext-credentials"}, "-allow-cleartext-credentials is for -insecure"},
		{"a metrics address no listener takes", []string{"-insecure", "-metrics-listen", "bogus"}, "-metrics-listen"},
		{"credentials without a line", []string{"-tls", p.tls, "-secrets", secretsWith(t, "# nobody\n")}, "hold no line"},
		{"a line in error", []string{"-tls", p.tls, "-secrets", secretsWith(t, "token a read-only\n")}, "line 1"},
		{"cert lines without CAs", []string{"-tls", p.tls, "-secrets", secretsWith(t, "cert ops read-write\n")}, "cert lines"},
		{"CAs and no role", []string{"-tls", p.tlsCA, "-secrets", credentialsFile(t)}, "no certificate has a role"},
		{"tokens in clear text", []string{"-insecure", "-secrets", credentialsFile(t), "-listen", ":0"}, "in clear text"},
		{"nobody off the host", []string{"-tls", p.tls, "-listen", ":0"}, "without authentication"},
	} {
		args := append([]string{"-listen", "127.0.0.1:0"}, withRouter(t, router, nil, c.args)...)
		err := Run(t.Context(), args, io.Discard, func(net.Addr, net.Addr) { t.Errorf("%s: the gateway serves", c.name) })
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %v; want %q", c.name, err, c.err)
		}
	}
}
