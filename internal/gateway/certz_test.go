package gateway

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	cpb "github.com/openconfig/gnsi/certz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	kitaccess "github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/store"
	"github.com/uubk/gnxi-kit/v2/testkit"
	"github.com/uubk/vyos-gnmi/v2/internal/targettest"
	"github.com/uubk/vyos-gnmi/v2/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/v2/schema"
)

// tlsCall makes a Capabilities to addr over TLS that trusts roots, with the
// client certificate cert, nil for none, and token, empty for none.
func tlsCall(t *testing.T, addr string, roots *x509.CertPool, cert *tls.Certificate, token string) error {
	t.Helper()
	conn := tlsConn(t, addr, roots, cert, token)
	_, err := gpb.NewGNMIClient(conn).Capabilities(t.Context(), &gpb.CapabilityRequest{})
	return err
}

func tlsConn(t *testing.T, addr string, roots *x509.CertPool, cert *tls.Certificate, token string) *grpc.ClientConn {
	t.Helper()
	cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	opts := append(targettest.Target(testTarget), grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearerToken(token)))
	}
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func pemOf(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

// chain is the certificate chain of an upload: c, with its key unless
// generated.
func chain(t *testing.T, c tls.Certificate, generated bool) *cpb.Entity_CertificateChain {
	t.Helper()
	cert := &cpb.Certificate{Type: cpb.CertificateType_CERTIFICATE_TYPE_X509, Encoding: cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM,
		CertificateType: &cpb.Certificate_RawCertificate{RawCertificate: pemOf("CERTIFICATE", c.Certificate[0])}}
	if generated {
		cert.PrivateKeyType = &cpb.Certificate_KeySource_{KeySource: cpb.Certificate_KEY_SOURCE_GENERATED}
	} else {
		der, err := x509.MarshalPKCS8PrivateKey(c.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		cert.PrivateKeyType = &cpb.Certificate_RawPrivateKey{RawPrivateKey: pemOf("PRIVATE KEY", der)}
	}
	return &cpb.Entity_CertificateChain{CertificateChain: &cpb.CertificateChain{Certificate: cert}}
}

func trust(a authority) *cpb.Entity_TrustBundle {
	return &cpb.Entity_TrustBundle{TrustBundle: &cpb.CertificateChain{Certificate: &cpb.Certificate{
		Type: cpb.CertificateType_CERTIFICATE_TYPE_X509, Encoding: cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM,
		CertificateType: &cpb.Certificate_RawCertificate{RawCertificate: pemOf("CERTIFICATE", a.cert.Raw)},
	}}}
}

// revoking is a CRL bundle of a that revokes c.
func revoking(t *testing.T, a authority, c tls.Certificate) *cpb.Entity_CertificateRevocationListBundle {
	t.Helper()
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: time.Now().Add(-time.Minute), NextUpdate: time.Now().Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{{SerialNumber: leaf.SerialNumber, RevocationTime: time.Now()}},
	}, a.cert, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return &cpb.Entity_CertificateRevocationListBundle{CertificateRevocationListBundle: &cpb.CertificateRevocationListBundle{
		CertificateRevocationLists: []*cpb.CertificateRevocationList{{
			Type: cpb.CertificateType_CERTIFICATE_TYPE_X509, Encoding: cpb.CertificateEncoding_CERTIFICATE_ENCODING_PEM,
			CertificateRevocationList: pemOf("X509 CRL", der),
		}},
	}}
}

type certzRotation = grpc.BidiStreamingClient[cpb.RotateCertificateRequest, cpb.RotateCertificateResponse]

// upload sends the entities, of the version, and returns the error of
// the answer.
func upload(t *testing.T, stream certzRotation, version string, force bool, entities ...any) error {
	t.Helper()
	up := &cpb.UploadRequest{}
	for _, e := range entities {
		entity := &cpb.Entity{Version: version, CreatedOn: 1700000000}
		switch x := e.(type) {
		case *cpb.Entity_CertificateChain:
			entity.Entity = x
		case *cpb.Entity_TrustBundle:
			entity.Entity = x
		case *cpb.Entity_CertificateRevocationListBundle:
			entity.Entity = x
		case *cpb.Entity_ExistingEntity:
			entity.Entity = x
		}
		up.Entities = append(up.Entities, entity)
	}
	if err := stream.Send(&cpb.RotateCertificateRequest{SslProfileId: "system_default_profile", ForceOverwrite: force,
		RotateRequest: &cpb.RotateCertificateRequest_Certificates{Certificates: up}}); err != nil {
		t.Fatal(err)
	}
	_, err := stream.Recv()
	return err
}

func finalizeCertz(t *testing.T, stream certzRotation) {
	t.Helper()
	if err := stream.Send(&cpb.RotateCertificateRequest{SslProfileId: "system_default_profile",
		RotateRequest: &cpb.RotateCertificateRequest_FinalizeRotation{FinalizeRotation: &cpb.FinalizeRequest{}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("after finalize_rotation: %v", err)
	}
}

// sign issues a server certificate of a for the CSR in PEM.
func sign(t *testing.T, a authority, csrPEM []byte) tls.Certificate {
	t.Helper()
	b, _ := pem.Decode(csrPEM)
	csr, err := x509.ParseCertificateRequest(b.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		t.Fatalf("the CSR: %v", err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: csr.Subject, IPAddresses: csr.IPAddresses,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, a.cert, csr.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}}
}

// certzGateway serves gNSI over TLS with p, client certificates of the
// role read-only, the tokens of credentialsFile and tokenAdmin as root,
// and its secrets and settings in dir.
func certzGateway(t *testing.T, p pki, dir string, clientCA bool) string {
	t.Helper()
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"}}`)
	secrets := filepath.Join(dir, "secrets")
	creds, err := os.ReadFile(filepath.Join(credentialsFile(t, "token root admin "+tokenAdmin), kitaccess.CredentialsKey))
	if err == nil {
		err = os.MkdirAll(secrets, 0o700)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(secrets, kitaccess.CredentialsKey), creds, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	tlsDir := p.tls
	if clientCA {
		tlsDir = p.tlsCA
	}
	args := []string{"-tls", tlsDir, "-secrets", secrets, "-settings", filepath.Join(dir, "settings"), "-client-cert-role", "read-only"}
	return serving(t, router, args, &testkit.Buffer{})
}

func TestCertz(t *testing.T) {
	p := newPKI(t)
	dir := t.TempDir()
	addr := certzGateway(t, p, dir, true)
	next, third := newAuthority(t, "next CA"), newAuthority(t, "third CA")
	certz := func(roots *x509.CertPool) cpb.CertzClient {
		return cpb.NewCertzClient(tlsConn(t, addr, roots, nil, tokenAdmin))
	}
	rotate := func(roots *x509.CertPool) certzRotation {
		t.Helper()
		stream, err := certz(roots).Rotate(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}

	if l, err := certz(p.ca.pool()).GetProfileList(t.Context(), &cpb.GetProfileListRequest{}); err != nil || len(l.GetSslProfileIds()) != 1 || l.GetSslProfileIds()[0] != "system_default_profile" {
		t.Errorf("GetProfileList: %v %v", l, err)
	}
	ecdsa := &cpb.CSRParams{CsrSuite: cpb.CSRSuite_CSRSUITE_X509_KEY_TYPE_ECDSA_PRIME256V1_SIGNATURE_ALGORITHM_SHA_2_256, CommonName: "gateway", IpAddress: "127.0.0.1"}
	if r, err := certz(p.ca.pool()).CanGenerateCSR(t.Context(), &cpb.CanGenerateCSRRequest{Params: ecdsa}); err != nil || !r.GetCanGenerate() {
		t.Errorf("CanGenerateCSR: %v %v", r, err)
	}

	// The server's certificate from a CSR the gateway generates.
	stream := rotate(p.ca.pool())
	if err := stream.Send(&cpb.RotateCertificateRequest{SslProfileId: "system_default_profile",
		RotateRequest: &cpb.RotateCertificateRequest_GenerateCsr{GenerateCsr: &cpb.GenerateCSRRequest{Params: ecdsa}}}); err != nil {
		t.Fatal(err)
	}
	resp, err := stream.Recv()
	if err != nil {
		t.Fatalf("GenerateCSR: %v", err)
	}
	signed := sign(t, next, resp.GetGeneratedCsr().GetCertificateSigningRequest().GetCertificateSigningRequest())
	if err := upload(t, stream, "cert-1", false, chain(t, signed, true)); err != nil {
		t.Fatalf("upload of the certificate: %v", err)
	}
	if err := tlsCall(t, addr, next.pool(), nil, tokenRead); err != nil {
		t.Errorf("a new connection to the new certificate: %v", err)
	}
	if err := tlsCall(t, addr, p.ca.pool(), nil, tokenRead); status.Code(err) != codes.Unavailable {
		t.Errorf("a new connection that trusts the CA before: %v", err)
	}
	finalizeCertz(t, stream)

	// A rotation that ends without finalize_rotation is rolled back.
	stream = rotate(next.pool())
	if err := upload(t, stream, "cert-1", false, chain(t, third.issue(t, "gateway", true), false)); status.Code(err) != codes.AlreadyExists {
		t.Errorf("upload of the version in place: %v", err)
	}
	stream = rotate(next.pool())
	if err := upload(t, stream, "cert-2", false, chain(t, third.issue(t, "gateway", true), false)); err != nil {
		t.Fatal(err)
	}
	if err := tlsCall(t, addr, third.pool(), nil, tokenRead); err != nil {
		t.Errorf("a new connection to the uploaded certificate: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Aborted {
		t.Errorf("a Rotate that ends without finalize_rotation: %v", err)
	}
	if err := tlsCall(t, addr, next.pool(), nil, tokenRead); err != nil {
		t.Errorf("a new connection after the roll back: %v", err)
	}

	// The CAs and the CRLs that client certificates are verified against.
	revoked, kept := p.other.issue(t, "revoked", false), p.other.issue(t, "kept", false)
	stream = rotate(next.pool())
	if err := upload(t, stream, "trust-1", false, trust(p.other), revoking(t, p.other, revoked)); err != nil {
		t.Fatalf("upload of the trust bundle and a CRL: %v", err)
	}
	before := p.ca.issue(t, "before", false)
	for _, c := range []struct {
		name string
		cert tls.Certificate
		ok   bool
	}{{"of the new CA", kept, true}, {"revoked", revoked, false}, {"of the CA before", before, false}} {
		if err := tlsCall(t, addr, next.pool(), &c.cert, ""); (err == nil) != c.ok {
			t.Errorf("a client certificate %s: %v", c.name, err)
		}
	}
	finalizeCertz(t, stream)

	// Profiles other than the server's.
	add := &cpb.AddProfileRequest{SslProfileId: "spare"}
	if _, err := certz(next.pool()).AddProfile(t.Context(), add); err != nil {
		t.Fatal(err)
	}
	if _, err := certz(next.pool()).AddProfile(t.Context(), add); status.Code(err) != codes.AlreadyExists {
		t.Errorf("AddProfile of a profile that exists: %v", err)
	}
	if _, err := certz(next.pool()).DeleteProfile(t.Context(), &cpb.DeleteProfileRequest{SslProfileId: "system_default_profile"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("DeleteProfile of the server's: %v", err)
	}

	// After a restart.
	again := certzGateway(t, p, dir, true)
	if err := tlsCall(t, again, next.pool(), &kept, ""); err != nil {
		t.Errorf("after a restart, a client certificate of the new CA: %v", err)
	}
	if err := tlsCall(t, again, next.pool(), &revoked, ""); err == nil {
		t.Error("after a restart, the revoked client certificate is let in")
	}
	if l, err := cpb.NewCertzClient(tlsConn(t, again, next.pool(), nil, tokenAdmin)).GetProfileList(t.Context(), &cpb.GetProfileListRequest{}); err != nil || len(l.GetSslProfileIds()) != 2 {
		t.Errorf("GetProfileList after a restart: %v %v", l, err)
	}
	if _, err := cpb.NewCertzClient(tlsConn(t, again, next.pool(), nil, tokenAdmin)).DeleteProfile(t.Context(), &cpb.DeleteProfileRequest{SslProfileId: "spare"}); err != nil {
		t.Errorf("DeleteProfile: %v", err)
	}

	// Certz keeps the certificate and the trust bundle in -tls, and after a
	// restart knows their versions.
	if raw, err := os.ReadFile(filepath.Join(p.tlsCA, store.CAKey)); err != nil || !bytes.Equal(raw, pemOf("CERTIFICATE", p.other.cert.Raw)) {
		t.Errorf("%s holds %q, %v; want the trust bundle rotated", store.CAKey, raw, err)
	}
	stream, err = cpb.NewCertzClient(tlsConn(t, again, next.pool(), nil, tokenAdmin)).Rotate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := upload(t, stream, "cert-1", false, chain(t, third.issue(t, "gateway", true), false)); status.Code(err) != codes.AlreadyExists {
		t.Errorf("after a restart, upload of the version in place: %v", err)
	}

	// A certificate the operator replaced since is served without the
	// version Certz gave the one before.
	fresh := p.ca.issue(t, "gateway", true)
	key, err := x509.MarshalPKCS8PrivateKey(fresh.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(filepath.Join(p.tlsCA, store.TLSCertKey), pemOf("CERTIFICATE", fresh.Certificate[0]), 0o600),
		os.WriteFile(filepath.Join(p.tlsCA, store.TLSKeyKey), pemOf("PRIVATE KEY", key), 0o600)); err != nil {
		t.Fatal(err)
	}
	replaced := certzGateway(t, p, dir, true)
	stream, err = cpb.NewCertzClient(tlsConn(t, replaced, p.ca.pool(), nil, tokenAdmin)).Rotate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := upload(t, stream, "cert-1", false, chain(t, third.issue(t, "gateway", true), false)); err != nil {
		t.Errorf("after the certificate is replaced, upload of the version Certz rotated before: %v", err)
	}
}

func TestCertzInitialTrust(t *testing.T) {
	p := newPKI(t)
	addr := certzGateway(t, p, t.TempDir(), false)
	roots := p.ca.pool()
	client := p.other.issue(t, "client", false)
	if err := tlsCall(t, addr, roots, &client, ""); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("a client certificate before trust is installed: %v", err)
	}
	stream, err := cpb.NewCertzClient(tlsConn(t, addr, roots, nil, tokenAdmin)).Rotate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := upload(t, stream, "trust-1", false, trust(p.other)); err != nil {
		t.Fatalf("installing the first trust bundle with a token: %v", err)
	}
	finalizeCertz(t, stream)
	if err := tlsCall(t, addr, roots, &client, ""); err != nil {
		t.Errorf("a client certificate after trust is installed: %v", err)
	}
	if err := tlsCall(t, addr, roots, nil, tokenRead); err != nil {
		t.Errorf("a token after trust is installed: %v", err)
	}
}
