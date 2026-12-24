#!/usr/bin/env python3
"""Captures the operational state of a VyOS router through its GraphQL API.

Sends read-only "Show…" queries only, one request per query, and writes each
answer to <out>/<name>.json together with how long it took. The peers of
each WireGuard interface, which no query answers, are the text of the
op-mode command "show interfaces wireguard <name> summary" through /show,
written to <out>/wireguard-<name>-show.json. The answers
hold addresses, MACs and neighbours of the network: look before sharing.

The router needs "set service https api graphql" and an API key.
Standard library only.
"""

import argparse
import json
import os
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# name of the output file, GraphQL query, arguments beside the key.
QUERIES = [
    ("system-version", "ShowVersion", ""),
    ("system-uptime", "ShowUptime", ""),
    ("system-cpu", "ShowSummaryCpu", ""),
    ("system-memory", "ShowMemory", ""),
    ("system-storage", "ShowStorage", ""),
    ("interfaces-summary", "ShowSummaryInterfaces", ""),
    ("interfaces-counters", "ShowCountersInterfaces", ""),
    ("interfaces", "ShowInterfaces", ""),
    ("interfaces-kernel", "ShowKernelInterfaces", ""),
    ("lldp-neighbors", "ShowNeighborsLldp", ""),
    # VyOS 2026.11 wants a state for the neighbour table: one query each.
    *[
        (f"neighbor-{family}-{state}", "ShowNeighbor", f"family: {family}, state: {state}")
        for family in ("inet", "inet6")
        for state in ("reachable", "stale", "failed", "permanent")
    ],
    ("route-inet", "ShowRoute", "family: inet"),
    ("route-inet6", "ShowRoute", "family: inet6"),
    ("route-summary-inet", "ShowSummaryRoute", "family: inet"),
    ("route-summary-inet6", "ShowSummaryRoute", "family: inet6"),
    ("bgp-summary", "ShowSummaryBgp", ""),
    ("bgp-neighbors", "ShowNeighborsBgp", ""),
    ("bgp-table-inet", "ShowBgp", "family: inet, family_modifier: unicast"),
    ("bgp-table-inet6", "ShowBgp", "family: inet6, family_modifier: unicast"),
    ("bridge", "ShowBridge", ""),
    ("bridge-vlan", "ShowVlanBridge", ""),
    ("bonding-lacp-neighbors", "ShowLacpNeighborsBonding", ""),
    ("vrf", "ShowVrf", ""),
    ("wireguard-interfaces", "ShowSummaryInterfaces", 'intf_type: "wireguard"'),
    # Never ShowPskIpsec: its answer holds the pre-shared keys.
    ("ipsec-connections", "ShowConnectionsIpsec", ""),
    ("ipsec-sas", "ShowSaIpsec", ""),
    # VyOS 2026.11 wants a state and an origin for the leases.
    *[
        (f"dhcp-{name}-{family}", query, f"family: {family}{arguments}")
        for family in ("inet", "inet6")
        for name, query, arguments in (
            ("pools", "ShowServerPoolStatisticsDhcp", ""),
            ("leases", "ShowServerLeasesDhcp", ", state: all, origin: local"),
            ("leases-remote", "ShowServerLeasesDhcp", ", state: all, origin: remote"),
            ("static", "ShowServerStaticMappingsDhcp", ""),
        )
    ],
]


def ask(url, context, key, query, arguments):
    data = f"key: {json.dumps(key)}"
    if arguments:
        data += ", " + arguments
    # A query operation: GraphQL runs no mutation inside it.
    document = f"query {{ {query}(data: {{{data}}}) {{ success errors op_mode_error {{ name message vyos_code }} data {{ result }} }} }}"
    request = urllib.request.Request(
        url.rstrip("/") + "/graphql",
        data=json.dumps({"query": document}).encode(),
        headers={"Content-Type": "application/json"},
    )
    started = time.monotonic()
    with urllib.request.urlopen(request, context=context, timeout=120) as response:
        body = response.read()
    return json.loads(body), time.monotonic() - started, len(body)


def show(url, context, key, path):
    """Runs the op-mode command "show" with the words of path."""
    data = urllib.parse.urlencode({"data": json.dumps({"op": "show", "path": path}), "key": key}).encode()
    request = urllib.request.Request(url.rstrip("/") + "/show", data=data)
    started = time.monotonic()
    try:
        with urllib.request.urlopen(request, context=context, timeout=120) as response:
            body = response.read()
    except urllib.error.HTTPError as err:
        body = err.read()
    return json.loads(body), time.monotonic() - started, len(body)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--url", required=True, help="URL of the router, like https://192.0.2.1")
    parser.add_argument("--key-file", required=True, help="file that holds the API key")
    parser.add_argument("--out", required=True, help="directory the answers are written to")
    parser.add_argument("--only", default="", help="capture only the answers whose name starts with this")
    parser.add_argument("--insecure", action="store_true", help="do not verify the router's certificate")
    args = parser.parse_args()

    with open(args.key_file) as f:
        key = f.read().strip()
    context = ssl.create_default_context()
    if args.insecure:
        context.check_hostname = False
        context.verify_mode = ssl.CERT_NONE
    os.makedirs(args.out, exist_ok=True)

    timings = []
    for name, query, arguments in QUERIES:
        if not name.startswith(args.only):
            continue
        try:
            answer, seconds, size = ask(args.url, context, key, query, arguments)
        except Exception as err:  # noqa: BLE001 - every failure is reported the same way
            print(f"{name:26} failed: {str(err).replace(key, '<key>')}")
            timings.append({"name": name, "query": query, "error": str(err).replace(key, "<key>")})
            continue
        result = (answer.get("data") or {}).get(query) or {}
        ok = bool(result.get("success"))
        errors = answer.get("errors") or result.get("errors")
        with open(os.path.join(args.out, name + ".json"), "w") as f:
            json.dump(answer, f, indent=1)
            f.write("\n")
        status = "ok" if ok else f"refused: {json.dumps(errors)[:120]}"
        print(f"{name:26} {seconds * 1000:7.0f} ms {size:9d} bytes  {status}")
        timings.append({"name": name, "query": query, "arguments": arguments, "ms": round(seconds * 1000), "bytes": size, "ok": ok})
    if "wireguard".startswith(args.only) or args.only.startswith("wireguard"):
        try:
            with open(os.path.join(args.out, "wireguard-interfaces.json")) as f:
                listed = json.load(f)["data"]["ShowSummaryInterfaces"]["data"]["result"] or []
        except (OSError, KeyError, TypeError, ValueError):
            listed = []
        for interface in listed:
            name = f"wireguard-{interface['ifname']}-show"
            path = ["interfaces", "wireguard", interface["ifname"], "summary"]
            try:
                answer, seconds, size = show(args.url, context, key, path)
            except Exception as err:  # noqa: BLE001 - every failure is reported the same way
                print(f"{name:26} failed: {str(err).replace(key, '<key>')}")
                timings.append({"name": name, "show": path, "error": str(err).replace(key, "<key>")})
                continue
            with open(os.path.join(args.out, name + ".json"), "w") as f:
                json.dump(answer, f, indent=1)
                f.write("\n")
            ok = bool(answer.get("success"))
            print(f"{name:26} {seconds * 1000:7.0f} ms {size:9d} bytes  {'ok' if ok else 'refused'}")
            timings.append({"name": name, "show": path, "ms": round(seconds * 1000), "bytes": size, "ok": ok})
    with open(os.path.join(args.out, "timings.json"), "w") as f:
        json.dump(timings, f, indent=1)
        f.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
