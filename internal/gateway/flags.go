package gateway

import (
	"context"
	"flag"
	"fmt"
	"io"

	kitaccess "github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/auth"
	"github.com/uubk/gnxi-kit/v2/metrics"
	"github.com/uubk/vyos-gnmi/v2/fleet"
)

type options struct {
	// places are where the gateway keeps its TLS, its secrets and its
	// settings; at are those.
	places kitaccess.Flags
	at     kitaccess.Places
	// targets are the routers the settings and the secrets name.
	targets targetSet
	// metricsListen is where the metrics are served over HTTP; "" for
	// nowhere.
	metricsListen string
}

func parseFlags(ctx context.Context, args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("vyos-gnmi", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o.places.Register(fs,
		"the API key of each router under "+fleet.APIKeyPrefix+"<name>, and what gNSI keeps of Certz and Credentialz. "+credentialsUsage,
		"It holds the routers under "+targetsKey+", each a target that a request names in the target of its gNMI prefix, or in the metadata "+
			auth.TargetKey+" of other calls; the target \"\" is the gateway, whose models "+fleet.Config.Module+" and "+fleet.State.Module+" tell of the routers and whose Set changes them, "+
			"their API keys in the secrets: "+targetsFormat+"; and the gNSI authorization policy and the versions of the credentials Credentialz rotated")
	fs.StringVar(&o.metricsListen, metrics.FlagListen, "", metrics.ListenUsage)
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	var err error
	if o.at, err = o.places.Open(); err != nil {
		return o, err
	}
	if o.at.Settings == nil || o.at.Secrets == nil {
		return o, fmt.Errorf("no routers: keep them under %s in -%s, and their API keys in -%s", targetsKey, kitaccess.FlagSettings, kitaccess.FlagSecrets)
	}
	o.targets, err = readTargets(ctx, o.at)
	return o, err
}
