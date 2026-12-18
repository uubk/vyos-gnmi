// Package routercred rotates SSH credentials in a VyOS configuration.
package routercred

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

	crpb "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/store"
	data "github.com/uubk/gnxi-kit/v2/tree"
)

// Routers returns the router a call is for, held for the call. An error
// carries a gRPC status.
type Routers func(ctx context.Context) (Held, error)

// Held is the router of a Rotate, which is not stopped until Release.
type Held struct {
	Name   string
	Router Router
	// Ending ends, with a gRPC status as its cause, when the router is to
	// stop: the Rotate then ends and puts back what it changed.
	Ending  context.Context
	Release func()
}

// Router changes the configuration of the router; device.Device is one.
// Errors carry a gRPC status.
type Router interface {
	Change(ctx context.Context, edit func(*data.Node) (*data.Node, error)) (*data.Snapshot, error)
}

const (
	// credentialzFile holds the versions of the credentials in force, by
	// router.
	credentialzFile = "credentialz.json" //nolint:gosec // a file name, no credential
	// sshCAName is the entry of "pki openssh" that holds the SSH CA.
	sshCAName = "gnsi-ssh-ca"
	// nameKey is the key leaf of the lists the credentials are kept in.
	nameKey = "name"
	// rollbackTimeout bounds putting back what a Rotate that did not
	// finalize changed.
	rollbackTimeout = 5 * time.Minute
)

// The kinds of credentials a version is kept for. The SSH CA belongs to
// the host, whose account is "".
const (
	kindAuthorizedKeys  = "authorized_keys"
	kindAuthorizedUsers = "authorized_users"
	kindPassword        = "password"
	kindSSHCA           = "ssh_ca_public_key"
)

// version is what the credential manager tells of the credentials it
// rotates.
type version struct {
	Version   string `json:"version"`
	CreatedOn uint64 `json:"created_on"`
}

// versions are the versions in force by kind and account.
type versions map[string]map[string]version

// credentials are the SSH credentials of the routers, kept in their
// configuration.
type credentials struct {
	store   store.Store
	log     *slog.Logger
	routers Routers

	mu sync.Mutex
	// rotating marks the routers with a Rotate in progress, one each.
	rotating map[string]bool
	// versions are those in force by router.
	versions map[string]versions
}

func New(ctx context.Context, s store.Store, log *slog.Logger, routers Routers) (crpb.CredentialzServer, error) {
	c := &credentials{store: s, log: log, routers: routers}
	c.rotating, c.versions = map[string]bool{}, map[string]versions{}
	if _, err := store.LoadJSON(ctx, s, credentialzFile, &c.versions); err != nil {
		return nil, fmt.Errorf("gNSI credentials: %w", err)
	}
	return &credentialzServer{c: c}, nil
}

type credentialzServer struct {
	crpb.UnimplementedCredentialzServer
	c *credentials
}

// rotation is one Rotate. What it changes is in force at once; once the
// stream ends without finalize, the paths it touched are put back as
// they were before its first change.
type rotation struct {
	c      *credentials
	ctx    context.Context
	target string
	router Router
	ending context.Context
	// release lets the router stop.
	release func()
	// before is the configuration before the first change.
	before  *data.Node
	touched []data.Path
	held    versions
	done    bool
}

func (c *credentials) begin(ctx context.Context) (*rotation, error) {
	h, err := c.routers(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rotating[h.Name] {
		h.Release()
		return nil, status.Errorf(codes.Unavailable, "another Rotate of the credentials of %q is in progress", h.Name)
	}
	c.rotating[h.Name] = true
	return &rotation{c: c, ctx: ctx, target: h.Name, router: h.Router, ending: h.Ending, release: h.Release, held: versions{}}, nil
}

// requests returns the next request of a Rotate's stream, or the cause of
// ending once that ends first.
func requests[Req any](stream interface {
	Recv() (*Req, error)
	Context() context.Context
}, ending context.Context) func() (*Req, error) {
	type received struct {
		req *Req
		err error
	}
	ch := make(chan received)
	go func() {
		for {
			req, err := stream.Recv()
			select {
			case ch <- received{req, err}:
			case <-stream.Context().Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return func() (*Req, error) {
		select {
		case <-ending.Done():
			return nil, context.Cause(ending)
		case r := <-ch:
			return r.req, r.err
		}
	}
}

// end puts back what the rotation changed unless it finalized.
func (r *rotation) end() {
	defer func() {
		r.c.mu.Lock()
		delete(r.c.rotating, r.target)
		r.c.mu.Unlock()
		r.release()
	}()
	if r.done || len(r.touched) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), rollbackTimeout)
	defer cancel()
	_, err := r.router.Change(ctx, func(tree *data.Node) (*data.Node, error) {
		for _, p := range r.touched {
			var err error
			if tree, err = data.Copy(tree, r.before, p); err != nil {
				return nil, status.Errorf(codes.Internal, "%v", err)
			}
		}
		return tree, nil
	})
	if err != nil {
		r.c.log.Error("the credentials a Rotate changed without finalize cannot be put back", "target", r.target, "err", err)
	}
}

// check refuses a version already in force, unless force.
func (r *rotation) check(kind, account string, v version, force bool) error {
	r.c.mu.Lock()
	old, ok := r.c.versions[r.target][kind][account]
	r.c.mu.Unlock()
	if ok && old.Version == v.Version && !force {
		return status.Errorf(codes.AlreadyExists, "the %s of %q in force have the version %q", kind, account, v.Version)
	}
	return nil
}

func (r *rotation) hold(kind, account string, v version) {
	if r.held[kind] == nil {
		r.held[kind] = map[string]version{}
	}
	r.held[kind][account] = v
}

// change makes the router hold what edit makes of its configuration.
func (r *rotation) change(edit func(*data.Node) (*data.Node, error)) error {
	_, err := r.router.Change(r.ctx, func(tree *data.Node) (*data.Node, error) {
		if r.before == nil {
			r.before = tree
		}
		touched := len(r.touched)
		out, err := edit(tree)
		if err != nil {
			r.touched = r.touched[:touched]
		}
		return out, err
	})
	return err
}

// set puts what value makes for the path of elems below the top container
// in place of what is there; a nil value removes it.
func (r *rotation) set(tree *data.Node, elems []data.Elem, value func(data.Path) (data.Value, error)) (*data.Node, error) {
	p, err := data.Resolve(tree.Schema(), append([]data.Elem{{Name: tree.Schema().Name}}, elems...))
	if err != nil {
		return nil, status.Errorf(codes.Internal, "the schema has no %v: %v", elems, err)
	}
	r.touched = append(r.touched, p)
	if value == nil {
		return data.Delete(tree, p)
	}
	v, err := value(p)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return data.Replace(tree, p, v)
}

// finalize keeps the versions of the credentials in force.
func (r *rotation) finalize() error {
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	mine := versions{}
	for kind, accounts := range r.c.versions[r.target] {
		mine[kind] = maps.Clone(accounts)
	}
	for kind, accounts := range r.held {
		if mine[kind] == nil {
			mine[kind] = map[string]version{}
		}
		maps.Copy(mine[kind], accounts)
	}
	kept := maps.Clone(r.c.versions)
	kept[r.target] = mine
	if err := store.SaveJSON(context.WithoutCancel(r.ctx), r.c.store, credentialzFile, kept); err != nil {
		return status.Errorf(codes.Internal, "the versions of the credentials cannot be kept: %v", err)
	}
	r.c.versions = kept
	r.done = true
	return nil
}

// account is what one request changes of one account.
type account struct {
	name    string
	version version
	edit    func(r *rotation, tree *data.Node, user []data.Elem) (*data.Node, error)
}

// accounts changes the accounts of one request in one commit.
func (r *rotation) accounts(kind string, force bool, accounts []account) error {
	for _, a := range accounts {
		if a.name == "" {
			return status.Errorf(codes.InvalidArgument, "the %s name no account", kind)
		}
		if err := r.check(kind, a.name, a.version, force); err != nil {
			return err
		}
	}
	err := r.change(func(tree *data.Node) (*data.Node, error) {
		for _, a := range accounts {
			user := []data.Elem{{Name: "system"}, {Name: "login"}, {Name: "user", Keys: map[string]string{nameKey: a.name}}}
			p, err := data.Resolve(tree.Schema(), append([]data.Elem{{Name: tree.Schema().Name}}, user...))
			if err != nil {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			if _, ok := data.Lookup(tree, p); !ok {
				return nil, status.Errorf(codes.NotFound, "the router has no account %q", a.name)
			}
			if tree, err = a.edit(r, tree, append(user, data.Elem{Name: "authentication"})); err != nil {
				return nil, err
			}
		}
		return tree, nil
	})
	if err != nil {
		return err
	}
	for _, a := range accounts {
		r.hold(kind, a.name, a.version)
	}
	return nil
}

// RotateAccountCredentials sets the authorized keys, principals and
// passwords of accounts of the router, which must exist.
func (z *credentialzServer) RotateAccountCredentials(stream grpc.BidiStreamingServer[crpb.RotateAccountCredentialsRequest, crpb.RotateAccountCredentialsResponse]) error {
	r, err := z.c.begin(stream.Context())
	if err != nil {
		return err
	}
	defer r.end()
	next := requests(stream, r.ending)
	for {
		req, err := next()
		switch {
		case errors.Is(err, io.EOF):
			return errUnfinalized
		case err != nil:
			return err
		}
		resp := &crpb.RotateAccountCredentialsResponse{}
		switch q := req.GetRequest().(type) {
		case *crpb.RotateAccountCredentialsRequest_Credential:
			err = r.authorizedKeys(q.Credential, req.GetForceOverwrite())
			resp.Response = &crpb.RotateAccountCredentialsResponse_Credential{Credential: &crpb.AuthorizedKeysResponse{}}
		case *crpb.RotateAccountCredentialsRequest_User:
			err = r.authorizedUsers(q.User, req.GetForceOverwrite())
			resp.Response = &crpb.RotateAccountCredentialsResponse_User{User: &crpb.AuthorizedUsersResponse{}}
		case *crpb.RotateAccountCredentialsRequest_Password:
			err = r.passwords(q.Password, req.GetForceOverwrite())
			resp.Response = &crpb.RotateAccountCredentialsResponse_Password{Password: &crpb.PasswordResponse{}}
		case *crpb.RotateAccountCredentialsRequest_Finalize:
			return r.finalize()
		default:
			return status.Error(codes.InvalidArgument, "a request of RotateAccountCredentials holds a credential, user, password or finalize")
		}
		if err != nil {
			return err
		}
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
}

var errUnfinalized = status.Error(codes.Aborted, "the stream ended without finalize: the credentials before are back in force")

func (r *rotation) authorizedKeys(req *crpb.AuthorizedKeysRequest, force bool) error {
	var accounts []account
	for _, c := range req.GetCredentials() {
		raw, err := authorizedKeys(c.GetAuthorizedKeys())
		if err != nil {
			code := codes.InvalidArgument
			if s, ok := status.FromError(err); ok {
				code = s.Code()
			}
			return status.Errorf(code, "the keys of %q: %s", c.GetAccount(), status.Convert(err).Message())
		}
		accounts = append(accounts, account{
			name:    c.GetAccount(),
			version: version{Version: c.GetVersion(), CreatedOn: c.GetCreatedOn()},
			edit: func(r *rotation, tree *data.Node, auth []data.Elem) (*data.Node, error) {
				var value func(data.Path) (data.Value, error)
				if raw != nil {
					value = func(p data.Path) (data.Value, error) { return data.ParseJSON(p, raw) }
				}
				return r.set(tree, append(auth, data.Elem{Name: "public-keys"}), value)
			},
		})
	}
	return r.accounts(kindAuthorizedKeys, force, accounts)
}

// authorizedKeys returns the entries of "public-keys" for keys as JSON, nil
// for none. An entry is named by the key's description, key-1, key-2, …
// without one.
func authorizedKeys(keys []*crpb.AccountCredentials_AuthorizedKey) ([]byte, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	type entry struct {
		Name    string `json:"name"`
		Key     string `json:"key"`
		Type    string `json:"type"`
		Options string `json:"options,omitempty"`
	}
	var entries []entry
	names := map[string]bool{}
	for i, k := range keys {
		typ, key, err := sshKey(k.GetAuthorizedKey(), k.GetKeyType())
		if err != nil {
			return nil, err
		}
		opts, err := sshOptions(k.GetOptions())
		if err != nil {
			return nil, err
		}
		name := k.GetDescription()
		if name == "" {
			name = fmt.Sprintf("key-%d", i+1)
		}
		if names[name] || strings.ContainsAny(name, "\r\n") {
			return nil, fmt.Errorf("the description %q is taken or not one line", name)
		}
		names[name] = true
		entries = append(entries, entry{Name: name, Key: key, Type: typ, Options: opts})
	}
	return json.Marshal(entries)
}

// sshKeyTypes are the names OpenSSH gives the key types.
var sshKeyTypes = map[crpb.KeyType]string{
	crpb.KeyType_KEY_TYPE_ECDSA_P_256: "ecdsa-sha2-nistp256",
	crpb.KeyType_KEY_TYPE_ECDSA_P_384: "ecdsa-sha2-nistp384",
	crpb.KeyType_KEY_TYPE_ECDSA_P_521: "ecdsa-sha2-nistp521",
	crpb.KeyType_KEY_TYPE_ED25519:     "ssh-ed25519",
	crpb.KeyType_KEY_TYPE_RSA_2048:    "ssh-rsa",
	crpb.KeyType_KEY_TYPE_RSA_3072:    "ssh-rsa",
	crpb.KeyType_KEY_TYPE_RSA_4096:    "ssh-rsa",
}

// sshKey reads a public key of type t, in base64 or as a line of OpenSSH,
// and returns the name of its type and its base64.
func sshKey(text []byte, t crpb.KeyType) (typ, key string, err error) {
	typ, ok := sshKeyTypes[t]
	if !ok {
		return "", "", fmt.Errorf("the key type %v is not supported", t)
	}
	fields := strings.Fields(string(text))
	switch {
	case len(fields) == 1:
		key = fields[0]
	case len(fields) > 1 && fields[0] == typ:
		key = fields[1]
	default:
		return "", "", fmt.Errorf("a key of type %s is its base64 or an OpenSSH line starting with %s", typ, typ)
	}
	blob, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return "", "", fmt.Errorf("the key is no base64: %w", err)
	}
	// The key starts with the name of its type, a string of SSH: its
	// length in four bytes, then its bytes.
	if len(blob) < 4+len(typ) || int64(binary.BigEndian.Uint32(blob)) != int64(len(typ)) || string(blob[4:4+len(typ)]) != typ {
		return "", "", fmt.Errorf("the key is no %s key", typ)
	}
	return typ, key, nil
}

// optionName is the form of an option of authorized_keys.
var optionName = regexp.MustCompile(`^[a-z0-9-]+$`)

// sshOptions writes the options of an authorized key as OpenSSH reads
// them; options with a value are refused.
func sshOptions(opts []*crpb.Option) (string, error) {
	var out []string
	for _, o := range opts {
		name := o.GetName()
		if _, named := o.GetKey().(*crpb.Option_Name); !named {
			name = strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(o.GetId().String(), "STANDARD_OPTION_"), "_", "-"))
		}
		if !optionName.MatchString(name) || name == "unspecified" {
			return "", fmt.Errorf("the option %q is no option of OpenSSH", name)
		}
		if o.GetValue() != "" {
			return "", status.Errorf(codes.Unimplemented, "the option %s has a value, which OpenSSH reads in quotes: VyOS takes no quote in a value", name)
		}
		out = append(out, name)
	}
	return strings.Join(out, ","), nil
}

// authorizedUsers sets the principals of accounts. The router takes no
// options for them.
func (r *rotation) authorizedUsers(req *crpb.AuthorizedUsersRequest, force bool) error {
	var accounts []account
	for _, p := range req.GetPolicies() {
		var users []string
		for _, u := range p.GetAuthorizedPrincipals().GetAuthorizedPrincipals() {
			if len(u.GetOptions()) > 0 {
				return status.Errorf(codes.Unimplemented, "the principal %q of %q has options: the router takes none", u.GetAuthorizedUser(), p.GetAccount())
			}
			users = append(users, u.GetAuthorizedUser())
		}
		accounts = append(accounts, account{
			name:    p.GetAccount(),
			version: version{Version: p.GetVersion(), CreatedOn: p.GetCreatedOn()},
			edit: func(r *rotation, tree *data.Node, auth []data.Elem) (*data.Node, error) {
				return r.set(tree, append(auth, data.Elem{Name: "principal"}), func(p data.Path) (data.Value, error) {
					return data.ParseList(p, users)
				})
			},
		})
	}
	return r.accounts(kindAuthorizedUsers, force, accounts)
}

// hashPrefixes are the prefixes of crypt(3) for the hashes.
var hashPrefixes = map[crpb.PasswordRequest_CryptoHash_HashType]string{
	crpb.PasswordRequest_CryptoHash_HASH_TYPE_CRYPT_MD5:       "$1$",
	crpb.PasswordRequest_CryptoHash_HASH_TYPE_CRYPT_SHA_2_512: "$6$",
}

// passwords sets the passwords of accounts: a plaintext one the router
// hashes, a hash as it is.
func (r *rotation) passwords(req *crpb.PasswordRequest, force bool) error {
	var accounts []account
	for _, a := range req.GetAccounts() {
		// The router hashes plaintext-password into encrypted-password;
		// the leaf not set is deleted.
		set, other, text := "plaintext-password", "encrypted-password", a.GetPassword().GetPlaintext()
		switch v := a.GetPassword().GetValue().(type) {
		case *crpb.PasswordRequest_Password_Plaintext:
		case *crpb.PasswordRequest_Password_CryptoHash:
			prefix, ok := hashPrefixes[v.CryptoHash.GetHashType()]
			if !ok || !strings.HasPrefix(v.CryptoHash.GetHashValue(), prefix) {
				return status.Errorf(codes.InvalidArgument, "the hash of %q is no MD5 ($1$) or SHA-512 ($6$) crypt hash of its type", a.GetAccount())
			}
			set, other, text = other, set, v.CryptoHash.GetHashValue()
		default:
			return status.Errorf(codes.InvalidArgument, "the request has no password for %q", a.GetAccount())
		}
		if text == "" {
			return status.Errorf(codes.InvalidArgument, "the password of %q is empty", a.GetAccount())
		}
		accounts = append(accounts, account{
			name:    a.GetAccount(),
			version: version{Version: a.GetVersion(), CreatedOn: a.GetCreatedOn()},
			edit: func(r *rotation, tree *data.Node, auth []data.Elem) (*data.Node, error) {
				tree, err := r.set(tree, append(auth, data.Elem{Name: set}), func(p data.Path) (data.Value, error) {
					return data.ParseScalar(p, text)
				})
				if err != nil {
					return nil, err
				}
				return r.set(tree, append(auth, data.Elem{Name: other}), nil)
			},
		})
	}
	return r.accounts(kindPassword, force, accounts)
}
