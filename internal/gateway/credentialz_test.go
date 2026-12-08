package gateway

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	crpb "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/gnmitest"
	"github.com/uubk/vyos-gnmi/internal/vyosfake"
	vyos "github.com/uubk/vyos-gnmi/schema"
)

// sshKeyBlob is the base64 of a public key of SSH whose type is typ.
func sshKeyBlob(typ string) string {
	var b []byte
	for _, s := range []string{typ, "0123456789abcdef0123456789abcdef"} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// configAt is the value at the names in the configuration the router gives.
func configAt(t *testing.T, router *vyosfake.Router, names ...string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(router.Config()), &v); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[n]
	}
	return v
}

type accountStream = grpc.BidiStreamingClient[crpb.RotateAccountCredentialsRequest, crpb.RotateAccountCredentialsResponse]

// send sends req on stream and returns the error of its answer.
func send[Req, Resp any](t *testing.T, stream grpc.BidiStreamingClient[Req, Resp], req *Req) error {
	t.Helper()
	if err := stream.Send(req); err != nil {
		t.Fatal(err)
	}
	_, err := stream.Recv()
	return err
}

func TestCredentialz(t *testing.T) {
	old := map[string]any{"old": map[string]any{"key": sshKeyBlob("ssh-rsa"), "type": "ssh-rsa"}}
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1","login":{"user":{"alice":{"authentication":{
		"encrypted-password":"$6$old","public-keys":{"old":{"key":"`+sshKeyBlob("ssh-rsa")+`","type":"ssh-rsa"}}}}}}},
		"service":{"ssh":{"port":"22"}}}`)
	dir := t.TempDir()
	creds := crpb.NewCredentialzClient(connect(t, gnsiServing(t, router, dir), tokenAdmin))
	accountRotate := func() accountStream {
		t.Helper()
		stream, err := creds.RotateAccountCredentials(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	ed := sshKeyBlob("ssh-ed25519")
	keys := func(version string, force bool) *crpb.RotateAccountCredentialsRequest {
		return &crpb.RotateAccountCredentialsRequest{ForceOverwrite: force, Request: &crpb.RotateAccountCredentialsRequest_Credential{Credential: &crpb.AuthorizedKeysRequest{
			Credentials: []*crpb.AccountCredentials{{Account: "alice", Version: version, AuthorizedKeys: []*crpb.AccountCredentials_AuthorizedKey{{
				AuthorizedKey: []byte(ed), KeyType: crpb.KeyType_KEY_TYPE_ED25519, Description: "alice@laptop",
				Options: []*crpb.Option{
					{Key: &crpb.Option_Id{Id: crpb.Option_STANDARD_OPTION_NO_X11_FORWARDING}},
					{Key: &crpb.Option_Name{Name: "no-pty"}},
				},
			}}}},
		}}}
	}
	finalize := &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Finalize{Finalize: &crpb.FinalizeRequest{}}}
	newKeys := map[string]any{"alice@laptop": map[string]any{"key": ed, "type": "ssh-ed25519", "options": "no-x11-forwarding,no-pty"}}

	// A rotation is in force at once and undone when the stream ends
	// without finalize.
	stream := accountRotate()
	if err := send(t, stream, keys("v1", false)); err != nil {
		t.Fatalf("keys: %v", err)
	}
	if got := configAt(t, router, "system", "login", "user", "alice", "authentication", "public-keys"); !reflect.DeepEqual(got, newKeys) {
		t.Errorf("keys in force during the rotation: %v", got)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Aborted {
		t.Errorf("a rotation without finalize: %v", err)
	}
	if got := configAt(t, router, "system", "login", "user", "alice", "authentication", "public-keys"); !reflect.DeepEqual(got, old) {
		t.Errorf("keys after a rotation without finalize: %v", got)
	}

	// Keys, principals and a password, finalized.
	stream = accountRotate()
	if err := send(t, stream, keys("v1", false)); err != nil {
		t.Fatalf("keys: %v", err)
	}
	users := &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_User{User: &crpb.AuthorizedUsersRequest{Policies: []*crpb.UserPolicy{{
		Account: "alice", Version: "u1", AuthorizedPrincipals: &crpb.UserPolicy_SshAuthorizedPrincipals{AuthorizedPrincipals: []*crpb.UserPolicy_SshAuthorizedPrincipal{{AuthorizedUser: "ops"}, {AuthorizedUser: "alice"}}},
	}}}}}
	if err := send(t, stream, users); err != nil {
		t.Fatalf("principals: %v", err)
	}
	password := &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Password{Password: &crpb.PasswordRequest{Accounts: []*crpb.PasswordRequest_Account{{
		Account: "alice", Version: "p1", Password: &crpb.PasswordRequest_Password{Value: &crpb.PasswordRequest_Password_CryptoHash{CryptoHash: &crpb.PasswordRequest_CryptoHash{
			HashType: crpb.PasswordRequest_CryptoHash_HASH_TYPE_CRYPT_SHA_2_512, HashValue: "$6$salt$hash"}}},
	}}}}}
	if err := send(t, stream, password); err != nil {
		t.Fatalf("password: %v", err)
	}
	if err := send(t, stream, finalize); !errors.Is(err, io.EOF) {
		t.Fatalf("finalize: %v", err)
	}
	auth := configAt(t, router, "system", "login", "user", "alice", "authentication")
	want := map[string]any{"public-keys": newKeys, "principal": []any{"ops", "alice"}, "encrypted-password": "$6$salt$hash"}
	if !reflect.DeepEqual(auth, want) {
		t.Errorf("authentication after finalize: %v", auth)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "credentialz.json")); err != nil || !json.Valid(raw) {
		t.Errorf("credentialz.json: %v %s", err, raw)
	}

	// The version in force again needs force_overwrite.
	stream = accountRotate()
	if err := send(t, stream, keys("v1", false)); status.Code(err) != codes.AlreadyExists {
		t.Errorf("the version in force again: %v", err)
	}
	stream = accountRotate()
	if err := send(t, stream, keys("v1", true)); err != nil {
		t.Errorf("the version in force with force_overwrite: %v", err)
	}
	stream.CloseSend()
	stream.Recv()

	refused := []struct {
		name string
		req  *crpb.RotateAccountCredentialsRequest
		code codes.Code
	}{
		{"unknown account", &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Credential{Credential: &crpb.AuthorizedKeysRequest{
			Credentials: []*crpb.AccountCredentials{{Account: "mallory"}}}}}, codes.NotFound},
		{"key of another type", &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Credential{Credential: &crpb.AuthorizedKeysRequest{
			Credentials: []*crpb.AccountCredentials{{Account: "alice", AuthorizedKeys: []*crpb.AccountCredentials_AuthorizedKey{{
				AuthorizedKey: []byte(sshKeyBlob("ssh-rsa")), KeyType: crpb.KeyType_KEY_TYPE_ED25519}}}}}}}, codes.InvalidArgument},
		{"option with a value", &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Credential{Credential: &crpb.AuthorizedKeysRequest{
			Credentials: []*crpb.AccountCredentials{{Account: "alice", AuthorizedKeys: []*crpb.AccountCredentials_AuthorizedKey{{
				AuthorizedKey: []byte(ed), KeyType: crpb.KeyType_KEY_TYPE_ED25519,
				Options: []*crpb.Option{{Key: &crpb.Option_Id{Id: crpb.Option_STANDARD_OPTION_FROM}, Value: "10.0.0.0/8"}}}}}}}}}, codes.Unimplemented},
		{"hash of another type", &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_Password{Password: &crpb.PasswordRequest{Accounts: []*crpb.PasswordRequest_Account{{
			Account: "alice", Password: &crpb.PasswordRequest_Password{Value: &crpb.PasswordRequest_Password_CryptoHash{CryptoHash: &crpb.PasswordRequest_CryptoHash{
				HashType: crpb.PasswordRequest_CryptoHash_HASH_TYPE_CRYPT_MD5, HashValue: "$6$salt$hash"}}}}}}}}, codes.InvalidArgument},
		{"principal with options", &crpb.RotateAccountCredentialsRequest{Request: &crpb.RotateAccountCredentialsRequest_User{User: &crpb.AuthorizedUsersRequest{Policies: []*crpb.UserPolicy{{
			Account: "alice", AuthorizedPrincipals: &crpb.UserPolicy_SshAuthorizedPrincipals{AuthorizedPrincipals: []*crpb.UserPolicy_SshAuthorizedPrincipal{{
				AuthorizedUser: "ops", Options: []*crpb.Option{{Key: &crpb.Option_Name{Name: "from"}, Value: "10.0.0.1"}}}}}}}}}}, codes.Unimplemented},
	}
	for _, c := range refused {
		if err := send(t, accountRotate(), c.req); status.Code(err) != c.code {
			t.Errorf("%s: %v, want %v", c.name, err, c.code)
		}
	}

	// The SSH CA and the authentication the SSH server allows.
	host, err := creds.RotateHostParameters(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ca := sshKeyBlob("ssh-rsa")
	if err := send(t, host, &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_SshCaPublicKey{SshCaPublicKey: &crpb.CaPublicKeyRequest{
		Version: "ca1", SshCaPublicKeys: []*crpb.PublicKey{{PublicKey: []byte("ssh-rsa " + ca + " ca@example"), KeyType: crpb.KeyType_KEY_TYPE_RSA_4096}},
	}}}); err != nil {
		t.Fatalf("SSH CA: %v", err)
	}
	if err := send(t, host, &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_AuthenticationAllowed{AuthenticationAllowed: &crpb.AllowedAuthenticationRequest{
		AuthenticationTypes: []crpb.AuthenticationType{crpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY},
	}}}); err != nil {
		t.Fatalf("allowed authentication: %v", err)
	}
	if err := send(t, host, &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_Finalize{Finalize: &crpb.FinalizeRequest{}}}); !errors.Is(err, io.EOF) {
		t.Fatalf("finalize: %v", err)
	}
	if got := configAt(t, router, "service", "ssh"); !reflect.DeepEqual(got, map[string]any{"port": "22", "trusted-user-ca": "gnsi-ssh-ca", "disable-password-authentication": map[string]any{}}) {
		t.Errorf("service ssh: %v", got)
	}
	if got := configAt(t, router, "pki", "openssh", "gnsi-ssh-ca", "public"); !reflect.DeepEqual(got, map[string]any{"key": ca, "type": "ssh-rsa"}) {
		t.Errorf("the SSH CA: %v", got)
	}
	for _, c := range []struct {
		name string
		req  *crpb.RotateHostParametersRequest
		code codes.Code
	}{
		{"CA of type ed25519", &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_SshCaPublicKey{SshCaPublicKey: &crpb.CaPublicKeyRequest{
			SshCaPublicKeys: []*crpb.PublicKey{{PublicKey: []byte(ed), KeyType: crpb.KeyType_KEY_TYPE_ED25519}}}}}, codes.InvalidArgument},
		{"no public keys", &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_AuthenticationAllowed{AuthenticationAllowed: &crpb.AllowedAuthenticationRequest{
			AuthenticationTypes: []crpb.AuthenticationType{crpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD}}}}, codes.InvalidArgument},
		{"server keys", &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_ServerKeys{ServerKeys: &crpb.ServerKeysRequest{}}}, codes.Unimplemented},
	} {
		stream, err := creds.RotateHostParameters(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := send(t, stream, c.req); status.Code(err) != c.code {
			t.Errorf("%s: %v, want %v", c.name, err, c.code)
		}
	}
}

// A Rotate open while its router is changed ends with Unavailable, and
// what it changed is put back before the router stops.
func TestCredentialzRouterChanged(t *testing.T) {
	router := vyosfake.New(t, vyos.Pinned().Pin.Version, `{"system":{"host-name":"r1"},"service":{"ssh":{"port":"22"}}}`)
	addr := gnsiServing(t, router, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	host, err := crpb.NewCredentialzClient(connect(t, addr, tokenAdmin)).RotateHostParameters(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := send(t, host, &crpb.RotateHostParametersRequest{Request: &crpb.RotateHostParametersRequest_AuthenticationAllowed{AuthenticationAllowed: &crpb.AllowedAuthenticationRequest{
		AuthenticationTypes: []crpb.AuthenticationType{crpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY},
	}}}); err != nil {
		t.Fatalf("allowed authentication: %v", err)
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(bearerToken(tokenAdmin)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := gpb.NewGNMIClient(conn).Set(ctx, &gpb.SetRequest{Update: []*gpb.Update{{Path: gnmitest.Path("/gateway/target[name=" + testTarget + "]/tls-insecure"),
		Val: &gpb.TypedValue{Value: &gpb.TypedValue_BoolVal{BoolVal: false}}}}}); err != nil {
		t.Fatalf("changing the router: %v", err)
	}
	if _, err := host.Recv(); status.Code(err) != codes.Unavailable {
		t.Errorf("the Rotate after its router changed: %v", err)
	}
	if got := configAt(t, router, "service", "ssh"); !reflect.DeepEqual(got, map[string]any{"port": "22"}) {
		t.Errorf("service ssh after the Rotate: %v", got)
	}
}
