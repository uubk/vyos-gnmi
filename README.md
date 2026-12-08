# vyos-gnmi

A gNMI gateway (with gNOI and gNSI) for VyOS routers running the rolling release. It presents a router's
configuration as a YANG-modelled tree, generated from the VyOS interface definitions, and applies each gNMI
Set as one commit through the VyOS HTTP API. Operational state is read through the router's GraphQL API.

Build with `make build`, or use `ghcr.io/uubk/vyos-gnmi`. Run `vyos-gnmi -h` for its flags.

Status: pre-alpha. Not affiliated with VyOS or Sentrium.
