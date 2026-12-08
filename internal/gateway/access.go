package gateway

import (
	"context"
	"crypto/tls"
	"log/slog"
	"maps"
	"slices"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	crpb "github.com/openconfig/gnsi/credentialz"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	kitaccess "github.com/uubk/gnxi-kit/access"
	"github.com/uubk/gnxi-kit/auth"
	"github.com/uubk/gnxi-kit/gnmi"
	"github.com/uubk/gnxi-kit/gnsi"
	"github.com/uubk/vyos-gnmi/gnoi"
)

// credentialsPoll is how often the credentials file is checked for changes.
const credentialsPoll = 2 * time.Second

// credentialsUsage describes the credentials file for the help of a flag.
const credentialsUsage = "The credentials, read again when they change, are lines of " +
	"\"token <name> <role> <token>\" for the metadata \"authorization: Bearer <token>\", " +
	"\"password <name> <role> <password>\" for the metadata username and password, " +
	"\"cert <name> <role>\" for a certificate with that common name or DNS, e-mail or URI name; " +
	"a role is read-only (Capabilities, Get, Subscribe), read-write (also Set, and Ping and Traceroute of gNOI) or admin (also SetPackage, Reboot, CancelReboot and Activate of gNOI, whose Verify and RebootStatus are read-only), a secret may be given as sha256:<hex>, " +
	"a line may end in expires=<RFC 3339 time>, and in targets=<patterns> to reach only the targets one of the patterns, separated by commas, matches: a name, or one that starts or ends in *"

// access is who may call the gateway: the transport credentials of the
// server and the gate of its calls.
type access struct {
	creds credentials.TransportCredentials
	gate  *auth.Gate
	// store is the credentials file, nil for none.
	store *auth.Store
}

// newAccess lets in the callers loaded lets in. serverTLS is the server
// TLS, nil for none; account, when not nil, is told of each call.
func newAccess(o options, loaded kitaccess.Access, log *slog.Logger, serverTLS *tls.Config, account func(context.Context, auth.Call)) access {
	a := access{creds: insecure.NewCredentials(), store: loaded.Credentials}
	if serverTLS != nil {
		a.creds = credentials.NewTLS(serverTLS)
	}
	a.gate = auth.New(auth.Options{
		Certificates:    loaded.Certificates(),
		CertificateRole: o.places.CertRole,
		Credentials:     a.store,
		Roles:           roles(),
		Targeted:        targeted(),
		// A change of the routers hands out their addresses and API keys.
		GatewayTarget: true,
		DefaultRoles:  map[string]auth.Role{gpb.GNMI_Set_FullMethodName: auth.Admin},
		Account:       account,
		Log:           log,
	})
	return a
}

// roles states the role each method of the services needs.
func roles() map[string]auth.Role {
	r := gnmi.Roles()
	maps.Copy(r, gnoi.Roles())
	maps.Copy(r, gnsi.Roles())
	return r
}

// targeted names the methods whose calls are for a router.
func targeted() map[string]bool {
	t := map[string]bool{}
	for _, m := range slices.Concat(gnmi.Targeted(), gnoi.Targeted(), []string{crpb.Credentialz_RotateAccountCredentials_FullMethodName, crpb.Credentialz_RotateHostParameters_FullMethodName}) {
		t[m] = true
	}
	delete(t, gpb.GNMI_Capabilities_FullMethodName)
	return t
}

// warn logs what the access leaves open.
func (a access) warn(o options, log *slog.Logger) {
	if o.places.Insecure {
		log.Warn("serving without TLS")
	}
	switch {
	case !a.gate.Enabled():
		log.Warn("serving without authentication on a loopback address: every process of this host has the role admin, "+
			"which changes the router, reads the secrets of its configuration and replaces its software; the credentials of -"+kitaccess.FlagSecrets+" and the client CAs of -"+kitaccess.FlagTLS+" authenticate clients",
			"listen", o.places.Listen)
	case o.places.Insecure && a.store != nil:
		log.Warn("tokens and passwords cross in clear text: the gateway serves without TLS")
	}
}
