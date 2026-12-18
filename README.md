# vyos-gnmi

A gNMI gateway (with gNOI and gNSI) for VyOS routers running the rolling release. It presents a router's
configuration as a YANG-modelled tree, generated from the VyOS interface definitions, and applies each gNMI
Set as one commit through the VyOS HTTP API. Operational state is read through the router's GraphQL API.

A change of the router's HTTPS API (`service https`) goes through the gateway like any other: VyOS commits it
after answering and restarts its API, and the gateway confirms it once the API answers again. Before changing the
router's certificate, make sure the gateway trusts both the current and the new one (it checks the router's
certificate against its host's CAs unless `tls-insecure` is set). Otherwise it cannot confirm the change, and the
router reverts it.

Changing the key the gateway signs in with (the entry of `service https api keys id` that `api-key-id` names,
`gnmi` unless stated) changes the gateway's key in the same change: it confirms with the new key and then keeps it
in its secrets. Should the gateway stop in between, it can no longer read the router: write the key the router holds
to the gateway's secrets as `api-key.<target name>` and restart it.

Build with `make build`, or use `ghcr.io/uubk/vyos-gnmi`. Run `vyos-gnmi -h` for its flags.

Status: pre-alpha. Not affiliated with VyOS or Sentrium.
