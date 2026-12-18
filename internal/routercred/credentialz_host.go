package routercred

import (
	"context"
	"errors"
	"io"
	"slices"

	crpb "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	data "github.com/uubk/gnxi-kit/v2/tree"
)

// sshService is the path of the router's SSH server.
var sshService = []data.Elem{{Name: "service"}, {Name: "ssh"}}

// RotateHostParameters sets the SSH CA the router's SSH server trusts for
// user certificates, and whether it takes passwords. Server keys, their
// generation, Glome and principal checks are not implemented: the
// router's API has no way to set or generate host keys.
func (z *credentialzServer) RotateHostParameters(stream grpc.BidiStreamingServer[crpb.RotateHostParametersRequest, crpb.RotateHostParametersResponse]) error {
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
		resp := &crpb.RotateHostParametersResponse{}
		switch q := req.GetRequest().(type) {
		case *crpb.RotateHostParametersRequest_SshCaPublicKey:
			err = r.sshCA(q.SshCaPublicKey)
			resp.Response = &crpb.RotateHostParametersResponse_SshCaPublicKey{SshCaPublicKey: &crpb.CaPublicKeyResponse{}}
		case *crpb.RotateHostParametersRequest_AuthenticationAllowed:
			err = r.allowedAuthentication(q.AuthenticationAllowed)
			resp.Response = &crpb.RotateHostParametersResponse_AuthenticationAllowed{AuthenticationAllowed: &crpb.AllowedAuthenticationResponse{}}
		case *crpb.RotateHostParametersRequest_Finalize:
			return r.finalize()
		case *crpb.RotateHostParametersRequest_ServerKeys, *crpb.RotateHostParametersRequest_GenerateKeys:
			return status.Error(codes.Unimplemented, "the router's API sets and generates no SSH host keys")
		case *crpb.RotateHostParametersRequest_Glome, *crpb.RotateHostParametersRequest_AuthorizedPrincipalCheck:
			return status.Error(codes.Unimplemented, "the router's SSH server has no Glome and no principal check tool")
		default:
			return status.Error(codes.InvalidArgument, "a request of RotateHostParameters holds no known request")
		}
		if err != nil {
			return err
		}
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
}

// sshServer refuses a router without an SSH server: setting one of its
// parameters would start it.
func sshServer(tree *data.Node) error {
	p, err := data.Resolve(tree.Schema(), append([]data.Elem{{Name: tree.Schema().Name}}, sshService...))
	if err != nil {
		return status.Errorf(codes.Internal, "the schema has no SSH service: %v", err)
	}
	if _, ok := data.Lookup(tree, p); !ok {
		return status.Error(codes.FailedPrecondition, "the router serves no SSH: \"service ssh\" is not configured")
	}
	return nil
}

// sshCA makes the router trust one SSH CA, kept as the "pki openssh"
// entry gnsi-ssh-ca, or none. VyOS takes one CA, of type ssh-rsa.
func (r *rotation) sshCA(req *crpb.CaPublicKeyRequest) error {
	keys := req.GetSshCaPublicKeys()
	if len(keys) > 1 {
		return status.Error(codes.Unimplemented, "the router trusts one SSH CA")
	}
	var key string
	if len(keys) == 1 {
		k := keys[0]
		if sshKeyTypes[k.GetKeyType()] != "ssh-rsa" {
			return status.Errorf(codes.InvalidArgument, "the router takes an SSH CA of type ssh-rsa only, not %v", k.GetKeyType())
		}
		var err error
		if _, key, err = sshKey(k.GetPublicKey(), k.GetKeyType()); err != nil {
			return status.Errorf(codes.InvalidArgument, "the SSH CA: %v", err)
		}
	}
	ca := []data.Elem{{Name: "pki"}, {Name: "openssh", Keys: map[string]string{nameKey: sshCAName}}}
	trusted := append(slices.Clone(sshService), data.Elem{Name: "trusted-user-ca"})
	err := r.change(func(tree *data.Node) (*data.Node, error) {
		if err := sshServer(tree); err != nil {
			return nil, err
		}
		if key == "" {
			tree, err := r.set(tree, trusted, nil)
			if err != nil {
				return nil, err
			}
			return r.set(tree, ca, nil)
		}
		tree, err := r.set(tree, ca, func(p data.Path) (data.Value, error) {
			return data.ParseJSON(p, []byte(`{"public":{"key":"`+key+`","type":"ssh-rsa"}}`))
		})
		if err != nil {
			return nil, err
		}
		return r.set(tree, trusted, func(p data.Path) (data.Value, error) { return data.ParseScalar(p, sshCAName) })
	})
	if err != nil {
		return err
	}
	r.hold(kindSSHCA, "", version{Version: req.GetVersion(), CreatedOn: req.GetCreatedOn()})
	return nil
}

// allowedAuthentication lets the router's SSH server take passwords or
// not. It always takes public keys and never keyboard-interactive.
func (r *rotation) allowedAuthentication(req *crpb.AllowedAuthenticationRequest) error {
	types := req.GetAuthenticationTypes()
	if !slices.Contains(types, crpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY) ||
		slices.Contains(types, crpb.AuthenticationType_AUTHENTICATION_TYPE_KBDINTERACTIVE) {
		return status.Error(codes.InvalidArgument, "the router's SSH server always takes public keys and never keyboard-interactive")
	}
	var disable func(data.Path) (data.Value, error)
	if !slices.Contains(types, crpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD) {
		disable = data.ParseFlag
	}
	return r.change(func(tree *data.Node) (*data.Node, error) {
		if err := sshServer(tree); err != nil {
			return nil, err
		}
		return r.set(tree, append(slices.Clone(sshService), data.Elem{Name: "disable-password-authentication"}), disable)
	})
}

// CanGenerateKey answers false: the router's API generates no SSH host
// keys.
func (z *credentialzServer) CanGenerateKey(context.Context, *crpb.CanGenerateKeyRequest) (*crpb.CanGenerateKeyResponse, error) {
	return &crpb.CanGenerateKeyResponse{}, nil
}
