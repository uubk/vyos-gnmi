# Known issues

Open bugs, accepted limits and cleanup work. Facts about VyOS were measured
on 2026.11.26-0016-rolling.

## Targets

- Replacing a target clears its remembered gNOI reboot reason. A gNOI stream
  ends when its target instance is removed.

- Under role-based authorization, target-scoped credentials cannot administer
  gateway-wide Acctz, Authz or Certz services.
- A line of the credentials with `targets=` limits its caller to those
  targets with one role; another role on other targets is another line,
  with another token. `-client-cert-role` reaches every target.
- An Authz policy sees a call's target as the header `x-gnoi-target`,
  which the gateway sets and a caller cannot. Probe names no target: it
  answers as for a call without the header.
- gNMI names the target in the prefix; the metadata `x-gnoi-target` may
  name it too, the same one. A request without one is for the gateway's
  own model. gNOI and Credentialz name it in the metadata alone, and are
  refused (InvalidArgument) without one. The key is this gateway's own,
  and icx-gnmi's: no convention was found to follow (gnmic 0.50 has
  none, and its proxy relays no gNOI).
- Capabilities names no target and heeds no `targets=`: it lists the
  models of every router and the gateway's own.
- The flags `-targets`, `-targets-shared`, `-reread`, `-state-poll`,
  `-state-max-routes`, `-state-max-bgp-prefixes`, `-guard`, `-allow-reboot`,
  `-save`, `-tls-cert`, `-tls-key`, `-client-ca`, `-auth-file`, `-gnsi-dir`,
  `-gnoi` and `-gnsi` are removed. gNMI, gNOI and gNSI are always served;
  target settings are in `gateway.json` and access is configured by the kit
  flags. The gRPC listener always uses TLS; `-tls` is required and an empty
  location generates a self-signed server certificate. With no `gateway.json`
  the gateway starts without routers; the first Set on `""` writes the file.
- A Set on the target `""` adds, changes or removes routers and
  rewrites `gateway.json`, the JSON of `vyos-gnmi-gateway` without the
  API keys, indented in the model's order: the file's own layout is lost,
  and it is readable by its owner alone whatever its mode was. It waits
  for the changes in progress on the routers it changes, up to their
  change timeout, and other Sets on `""` wait for it; one whose caller
  gives up before its turn is not made, one in its turn is.
- A changed router is started again: its calls in progress drain, and
  its subscriptions end with Unavailable, as do those of a removed one.
  A Delete of `/` without a target, as a client of a single router sends
  it, reaches the gateway and removes every router.
- What a router runs with (`reread`, `save`, `guard`, `allow-reboot`,
  `state-poll` and the two state caps) is stated in `gateway.json`: by
  the router's entry, else by the `defaults`. A Set of either starts again
  the routers in force it changes, and those alone. The defaults are
  refused as given even where every router states the member itself.
- A router has the API key the secrets hold as `api-key.<name>`: a router
  without one is refused at the start, and so is a Set that adds a router
  without a key or moves one to another address without a new key. Reads
  show every key as `redacted`; a Set that sends `redacted` keeps the stored
  key of a router left at its address, with its certificate checked no
  less. For a verified router, changing its effective CA bundle or pin,
  switching verification modes, or disabling verification requires the
  key again. The key of a router removed leaves the secrets.
- For HTTPS, `ca` replaces the host's CAs and still checks the hostname.
  `cert-sha256` checks only the exact leaf certificate. A target cannot
  use both, or combine either with `tls-insecure: true`. An empty `ca` or
  `cert-sha256` on a target clears that inherited value.
- A Set on the gateway's own model needs the role admin; under an Authz
  policy, the policy alone decides it. Its statuses are read from the
  routers' devices every second, so ON_CHANGE reports a change up to a
  second late; `since` is the gateway's clock. A caller whose line has
  `targets=` does not reach it, as it names every router; under an Authz
  policy it is a call without the header `x-gnoi-target`.
- Acctz records the target as `component_name`, which gNSI means for a
  component of the device. A call refused before its target is read (the
  prefix and the metadata name two, a path names one, a stream sends no
  subscription list first, a gNOI or Credentialz call names none) is not
  recorded.
- The versions of Credentialz are kept by a router's name: a router renamed
  in `gateway.json` has none, and a router later given that name, at any
  address, has those of the one before.

## Changes

- A router whose `commit-confirm action` is `reboot` (the VyOS default)
  cannot be switched to `reload` through a guarded gateway: the change is
  refused like any other. Set it on the router, or state `allow-reboot`
  (or `guard` 0) for the router in `gateway.json` once.
- A commit that takes longer than the guard window is reported as
  Unavailable and the gateway refuses changes for a window, although the
  change may hold.
- VyOS commits a change of `service https`, which the router's API runs
  on, after its answer and restarts the API. The gateway takes the change
  to hold once a confirm stops the commit-confirm timer, and without guard
  once it can read the router, retrying within the change timeout. It
  reaches the router only as the change leaves it: before a change of the
  router's certificate, the gateway's trust settings have to accept both
  the current and the new one. A leaf pin cannot accept both, so a pinned
  router cannot confirm a change to a different certificate. A change of
  the listen address cuts the gateway off.
- A change of the key of the router's API key entry that `api-key-id`
  names (`gnmi` unless stated) changes the gateway's key with it: the
  gateway confirms with the new key and writes it to its secrets once the
  change holds. A gateway that stops between the commit and that write
  is left with a key the router no longer takes, or, when it stops before
  the confirm, the router reverts. Either way it cannot read the router:
  put the key the router holds into the gateway's secrets as
  `api-key.<name>` and restart it. Infra's Secrets hold both values. Not reached, the change is reported as Unavailable and the
  router reverts it. Without guard the change is reported once the router
  answers, possibly before its commit ends.
- Commit-confirm with a change of `service https` once left a `KeyError:
  'IN_COMMIT_CONFIRM'` in the API's log of VyOS 2026.11.26-0016-rolling,
  after which the API refused commits for a minute.
- When someone else's change of `service https` waits in the router's
  session, the router commits the gateway's change along with it, after
  its answer.
- VyOS takes no single or double quote in a value. The schema does not
  know, so the refusal comes from the router (InvalidArgument).
- A value with a newline was never tried on a router.
- A replace leaves configuration the schema does not know below its path
  on the router (it is logged when read, and not served); a delete
  removes it with the rest.
- A redirect answered to a change is reported like a change sent with its
  outcome unknown, and changes are refused for a window; redirects are not
  followed, as the request carries the key.
- An update whose body holds `"<leaf-list>": []` below its path leaves the
  leaf-list alone; at the path itself it removes it.
- A client that cancels while the router is read before a change gets
  Unavailable, not Canceled.
- With a change in flight, shutdown waits for it: up to about 13 minutes
  with the default guard, 16 with a guard of 5 minutes or more and 11
  without guard, when the router answers slowly at every step. A
  supervisor's stop timeout shorter than that kills the gateway
  mid-change; with the guard the router reverts a commit that was not
  confirmed.
- When serving gNMI fails, the server is not stopped: the gateway ends
  after the changes in flight, and calls that are open are not cut.
- A change is answered as sent with its outcome unknown, and changes are
  refused for a window, although nothing reached the router, when net/http
  had a connection for its request before the failure (a retry after a
  failed attempt on a kept connection), when the TLS handshake fails other
  than in verifying the certificate, and when it goes through a proxy.
- A Set cut by shutdown while the router is read before its change is
  answered Unavailable with the read's message, not that the gateway is
  stopping.

## Metrics

- `-metrics-listen` serves `/metrics`, `/healthz` and `/readyz` over HTTP
  without authentication: the names of the routers, whether their
  configuration is read, and the counts of the calls. A scrape reads what
  the gateway holds and asks no router anything.
- A router is ready once its configuration is read, and not any more while
  it is withdrawn. `/readyz` is 200 once one router is.
- `vyos_gnmi_config_loaded`, `vyos_gnmi_config_last_read_timestamp_seconds`
  and `vyos_gnmi_config_read_failures_total` cover every configured target.
  `vyos_gnmi_sets_total` counts the VyOS outcomes `applied`, `refused`,
  `failed` and `unknown`; a successful Set that changes nothing counts as
  `applied`, and a change that cannot be read before anything is sent counts
  as `unknown`. A change refused because the gateway stops, or its router is
  changed, before it is sent is not counted.

## gNMI

- Capabilities is gateway-wide. PROTO is for Get and Subscribe on named
  routers, not the gateway's own model. It sends individual typed leaves.
- A subscription is admitted when it opens and runs on when its
  credentials expire or leave the credentials file.
- A value at `/` that is not JSON is InvalidArgument; other unsupported
  kinds are Unimplemented.
- A subscription list with an unknown mode is served as STREAM.
- A POLL subscription ends with Unavailable when a model one of its
  paths names loses its data; a STREAM keeps running and sends nothing
  for that path. POLL at the root with a state model missing has no test.
- The root asked with an origin that names a state model without data
  answers without an update, not Unavailable.
- An entry of a list addressed by a path is found by going through the
  list.

## gNOI

- The lab tests install an ISO from a server on the lab host, which takes
  seconds. Not known: whether an add over a slow link ends within the
  600 s nginx gives the router's API.
- The hash of SetPackage is not checked: the router downloads the image,
  which the gateway never sees. The router checks the ISO's own
  checksums, and its signature when `<url>.minisig` exists; without one
  it installs the image unsigned.
- The router's API takes no credentials, source address or VRF for the
  download: the router downloads in its default VRF.
- The router boots an image it installs next. Without `activate` the
  gateway sets the image before back with a second call; when that
  fails, the router boots the new image.
- An add whose answer is lost, or that runs past 11 minutes, has an
  unknown outcome: the router may install the image and boot it next.
- The router refuses to install while it holds unsaved changes (as with
  `save` false), on a live-booted system, and with less than 2 GB free.
- Shutdown waits for an image being installed: up to about 12 minutes.
- Reboot is COLD only, now or in whole minutes; its message is logged,
  not sent to the router. RebootStatus tells it as the reason of the
  reboot scheduled last through the gateway. The gateway keeps it in
  memory: it is lost on restart, and a reboot scheduled on the router
  itself shows the reason of the one before.
- RebootStatus reads `show reboot`, whose time is in the router's time
  zone at its current offset; across a change of daylight saving time
  the time is off by that change. It tells neither count nor the outcome
  of the last reboot.
- Reboot and Activate refuse only a change whose save failed: with
  `save` false they lose the changes since the last save without force.
- Verify tells the name of the running image, which is its version unless
  it was named otherwise, and never an activation_fail_message: the router
  tells of no image it fell back from.
- Ping takes only count (1 to 10) and network_instance; Traceroute only
  network_instance, by ICMP over TTLs 1 to 30 with one probe per hop:
  the router's API has no other options. Both answer once the router is
  done, not reply by reply. The router resolves a name to IPv4 only.
- The output of both is read as the source at the pin prints it: iputils
  ping, and mtr's JSON report, which `mtr_execute.py` prints as a Python
  value, not as JSON. The lab router printed both so for its loopback, a
  route of one hop; a hop that does not answer was not seen.
- OS.Install and the rest of System are not implemented.

## gNSI

- Acctz records the calls to the gateway's gRPC server only: not the
  router's SSH, console or HTTP API.
- Acctz keeps the last 10000 records in memory: a restart loses them.
- A call is recorded once, when the gate lets it in or refuses it. A
  unary call carries its request as payload, a stream none. Router Set
  records omit values; a Set of the gateway's own model has no payload.
- A bearer token has no authentication type in gNSI: its records have
  none.
- An Authz policy decides every call in place of the roles, Authz's own
  among them: one that lets nobody rotate it is undone only by removing
  `authz.json` from `-settings` and restarting the gateway. Without a
  policy, the roles decide, and Authz needs the role admin where gNSI
  lets everyone call it.
- A principal of an Authz policy is the caller's name: the name of its
  line in the credentials, or the first of the common name and the DNS,
  e-mail and URI names of its certificate. A SPIFFE ID matches only as
  the first name of a certificate without a common name.
- Probe without a policy answers by the caller's role, which it finds by
  name in the credentials; gNSI answers PERMIT.
- There is one Authz policy: `authz_profile_id` names no other. A call
  let in runs on after a rotation.
- Certz's `system_default_profile` is the gateway's server TLS. What a
  rotation finalized of it is written to `tls.crt`, `tls.key` and
  `ca.crt` in `-tls`; `certz.json` in `-secrets` keeps its versions. A new
  connection takes the profile in force; one open stays as it is.
- Certz takes a trust bundle or CRLs only of a gateway whose `-tls` holds
  `ca.crt`: without it the gateway authenticates no client
  certificate. A CRL is checked against the verified chain, its next
  update not.
- Profiles other than `system_default_profile` are kept, and used by no
  service. Authentication policies, IDevID certificates and keys, and
  integrity manifests are not implemented; a PKCS#7 trust bundle is read
  as PEM certificates only. A key generated for a CSR lives as long as
  its Rotate.
- Credentialz changes the router's configuration, one commit per
  request; a Rotate that ends without finalize puts back what it touched
  in a commit of its own. An open Rotate holds its router: a change of
  the router through the gateway's own model, or the gateway's stop,
  ends it with Unavailable and waits until it is put back. The versions
  are kept in `credentialz.json` and served by no telemetry.
- Credentialz takes options of an authorized key without a value only
  (`no-pty`, `restrict`, …): OpenSSH reads a value in quotes, and VyOS
  takes no quote in a value. A principal takes no options.
- The router trusts one SSH CA, of type ssh-rsa, kept as the `pki
  openssh` entry `gnsi-ssh-ca`. Its SSH server always takes public keys
  and never keyboard-interactive: Credentialz sets only whether it takes
  passwords. A plaintext password is hashed by the router; until then it
  crosses the API as configuration, and the gateway logs that the router
  holds something else than was sent.
- Server keys, key generation, Glome, principal checks and
  GetPublicKeys are not implemented: the router's API neither sets nor
  generates host keys, and shows their fingerprints only.
- Credentialz has run against the fake router only.

## State

- A subscription to a state area before its first successful poll can
  return Unavailable even when the configuration is ready.
- `ShowKernelInterfaces` shares a GraphQL request with summary and
  counters, but the router still computes and sends the kernel list.
  Multi-field polling has only been tested against the fake. A failed
  kernel field omits indexes, link flags, bridge-port details and raw
  counters; kernel-only interfaces are not served. Bridge member state is
  tested with synthetic data, not a populated bridge capture.
- `oper-state` can be `unknown` even on a working interface. VyOS reports
  baseline-adjusted counters only for `up` and `unknown`. `rx-errors`,
  `tx-errors`, `rx-multicast-packets` and `tx-collisions` are kernel totals
  independent of the VyOS clear baseline and may appear on down links.
- The router has no query for neighbours in the kernel's transient states
  (delay, probe, incomplete). A neighbour that was served and is in no
  answer is served for one more poll with the state `MISSING`, then
  dropped; one that is new and in such a state is not seen until a later
  poll.
- ON_CHANGE on counters reports at every poll; SAMPLE is the fitting mode.
- GraphQL covers the standardized op-mode scripts only, and has to be
  enabled on the router (`set service https api graphql`).
- VyOS has no read-only API key: the state side holds the key that can
  change the router, and sends query operations and the show commands
  of DHCP and WireGuard only.
- An LLDP neighbour is named by its system name. Two with the same name
  on one interface are `name` and `name-2` in the router's order, which
  may swap between polls. lldpd announces the host name it read when it
  started: a neighbour whose host name changed keeps its old name until
  its LLDP service restarts.
- A router whose API accepts connections and never answers is logged
  `no answer within` once per area for as long as it lasts: a query that
  hangs is not told from one that is slow. A router that takes no
  connection (refused, or not made within 10 s) is one fault of the
  router, logged once; a connection not made within 10 s after an attempt
  on a kept one is the area's own `no answer within`.
- While the router's API restarts it answers 502 with an HTML page, whose
  first line is the cause logged.
- Values that do not fit the model are logged as one line naming each;
  with many of them changing from poll to poll that is a long line at
  every poll.
- An answer with top-level `errors` and status 200 is reported without
  the router's message.
- A state query that hangs is given up after the area's interval, at
  least 30 s; nothing shorter can be set.
- Routes, BGP and the BGP table are those of the default VRF; the routes
  those of the main table, the BGP table IPv4 and IPv6 unicast only.
- A family with more routes than `state-max-routes` is served with its
  counts and without its routes. The default, 10000, is what keeps
  `ShowRoute` below 2 s on the router (165 ms for 1008 routes on a lab
  VM).
- A family with more prefixes than `state-max-bgp-prefixes` is served
  with `prefixes-total` and `table-omitted`, without its prefixes. The cap
  counts prefixes, not paths. The default, 10000, rests on `ShowBgp` of a
  lab VM over an ssh tunnel (23 ms for 2 prefixes with three paths; at two
  paths a prefix 193 ms for 1003, 494 ms for 3003): about 1.7 s at 10000.
  At three paths a prefix 10000 prefixes take about 2.6 s and 10 MB. On a
  workstation the gateway reads a family at the cap in about 0.4 s with
  105 MB of heap at two paths a prefix, 0.6 s with 150 MB at three, and
  keeps 35 MB (50 MB) a tree; the tree of the poll before is held while
  the next is built.
- The limits of the routing table and of the BGP table are each sized
  for about 2 s of the router's time, and both tables are read every
  third interval: at both limits the two add up.
- The table of a family whose count moves around its limit, routes or
  BGP, is deleted and sent again whole to ON_CHANGE subscribers at each
  crossing.
- The BGP table has no communities, large communities, aggregator,
  originator or cluster list: FRR gives them only for a single prefix, and
  `ShowBgp` asked for one fails (`InternalError`). What is advertised to or
  received from one neighbour is not served: the API has no query for it.
- The summary and the table of a family are two queries, for routes as
  for the BGP table: counts and entries can disagree for one poll.
- Several routes of one protocol to one prefix (`fe80::/64` is
  `connected` once per interface) are `protocol`, `protocol-2`, … in the
  router's order: when one comes or goes, those after it change their
  key.
- Several paths of one peer to one prefix in the BGP table are likewise
  `peer`, `peer-2`, …; `peer-2` is no address, so it is ordered after all
  addresses, away from `peer`. Such paths (add-path) were not seen on a
  router and are tested with a made-up table.
- Which of two equal BGP paths is best depends on the sessions' history
  (`Older Path` picks the session that came up first): when a session
  comes up again, ON_CHANGE can report `bestpath`, `selection-reason` and
  `multipath` of the prefix's paths.
- VyOS resolves BGP next hops through the default route unless `system ip
  nht no-resolve-via-default` is set: a path whose next hop only that
  route reaches is `valid`.
- `loc-prf` is present only when a policy sets it. `link-local-only` is
  `false` on a global IPv6 next hop and absent on a link-local one, as the
  router gives it.
- ON_CHANGE on a neighbour's `message-stats` reports at every poll;
  SAMPLE is the fitting mode.
- BGP that is configured without a neighbour answers both queries as a
  router without BGP does (`{}` and `[]`): it is logged as not configured
  and served empty, without its AS and router id, and without a BGP table
  although `ShowBgp` answers the networks it originates.
- A BGP session that is down has a new `port-local` at every attempt to
  connect, about every two minutes; ON_CHANGE reports it.
- **Workaround to drop:** `ShowServerLeasesDhcp` answers HTTP 500 as soon
  as the server has a lease to list (`kea_get_server_leases` puts a Python
  `timedelta` into `remaining`, which the API cannot write as JSON). The
  leases of that family are then read from the text table of the op-mode
  command `show dhcp server leases` (`show dhcpv6 server leases`) through
  the REST endpoint `/show`: `state/dhcp_show.go`, one of the two places
  the state side asks anything but a GraphQL query. The query is asked first at
  every poll, so a router that answers it is never asked for the text.
  When the pinned build answers the query with a lease, delete that file;
  `Querier.Show` stays for WireGuard. The lab test of the leases must
  still pass.
- What the text costs: a lease has no `domain`. The table's times are in
  the router's time zone, which it does not name, so `end` is the
  gateway's clock plus the remaining time (held from poll to poll like
  the other computed times) and `start` (`last-communication`) lies
  before it by the distance of the table's two times: an hour off for a
  lease that spans a change of daylight saving time. A table printed in
  another form is not read: the family then has `leases-omitted` and no
  leases, with one line in the log. The lease leaves as the query gives
  them are tested with answers made up from the VyOS sources only.
- On the lab router after a restart of both VMs, `show dhcpv6 server
  leases` (also with `state all`) listed no lease while Kea logged
  `DHCP6_LEASE_REUSE` of lab2's address from its lease file, and lab2
  held it: the inet6 leases are empty and `TestLabDHCP` fails. The cause
  is not known.
- Leases are asked with `origin: local` only; what `origin: remote` adds
  with a high-availability peer was not seen.
- The leases have no cap: a family is read whole at every poll.
- DHCP is that of the default VRF. Relay and the router's own client
  leases are not served.
- Several static mappings of one name in a family are `name`, `name-2`, …
  in the router's order: when one comes or goes, those after it change
  their key.
- `storage` is the one filesystem the router reports, and absent on a
  live-booted system.
- The load averages have two fraction digits; the router gives three
  (`0.005` is served as `0.01`).
- ON_CHANGE on the load, memory and storage of the system reports at
  about every poll; SAMPLE is the fitting mode.
- A DHCPv6 pool with a range of 2^64 addresses or more (a whole /64) has
  no `size`, and no `available` when that does not fit 64 bits either;
  both are logged as values that do not fit the model.
- `boot-time`, `established-at` and `installed-at` are the gateway's
  clock minus the age the router gives: a gateway whose clock is off
  shifts them. They hold while they differ by at most 2 s from poll to
  poll.
- The router's API writes the name of an SA's connection in lower case
  with `_` (`LAB2` is `lab2`, `ra-RA` is `ra_ra`): `sa/name` is that, not
  the key of `connection`.
- An IKE rekey gives the SA a new `unique-id`: ON_CHANGE reports the old
  one deleted and a new one with its child SAs.
- ON_CHANGE on a child SA's `counters` reports at every poll with
  traffic; SAMPLE is the fitting mode.
- An IPsec daemon that is stopped answers like a router without IPsec:
  the area is logged as not configured and served empty.
- A remote-access session with EAP was not seen on a router (VyOS alone
  has no EAP client): `remote-eap-id` is tested with a made-up SA. A
  session with a certificate and a virtual address was.
- No state is served for VRFs, bridges, bonding and OpenVPN.
  What stands in the way, read in the op-mode sources and not tried with
  such a configuration: `ShowRoute` builds its command from `table` where
  it means `vrf`, so a VRF's routes are not listed by name (a VRF that
  does not exist answers `[]`); the BGP summary and neighbours take no
  VRF; `ShowVrf` has no table number; the bonding queries cover 802.3ad
  bonds only; OpenVPN reports clients in server mode only, and counters
  as rounded text.
- VyOS 2026.11.26-0016-rolling has no query for WireGuard peers
  (`interfaces_wireguard.py` is no standardized op-mode script). The
  interfaces come from `ShowSummaryInterfaces` with `intf_type:
  "wireguard"`, their peers from the text of `show interfaces wireguard
  <name> summary` through `/show` (`state/wireguard.go`), one command per
  interface every third interval. A text of another form, or a command
  the router refuses, gives `peers-omitted` and one line in the log.
- What the text costs: `rx-bytes` and `tx-bytes` are rounded down to a
  whole KiB, MiB, GiB, TiB or PiB, as hurry.filesize prints them, and
  exact below 1 KiB. `latest-handshake` is the gateway's clock minus an
  age in whole seconds. Only peers of the configuration that the kernel
  has are listed, by their name in the configuration: a disabled peer is
  absent. The router's `status` (a handshake within five minutes) is not
  served.
- The WireGuard state is tested with summaries made up from the sources
  only; `TestLabWireGuard` reads it from a router and has not run.
- A WireGuard interface with a private key and peers has not been
  written to a router through the gateway: `TestLabWireGuard`, which
  needs both lab routers, does that with 200 peers and has not run. Open
  until it has: whether a commit that adds or removes one peer cuts the
  sessions of the others, and how long that Set takes. Read in vyos-1x at
  `VYOS_1X_COMMIT` and not measured: such a commit applies every peer
  again with one `wg set` and removes only the peers gone from the
  configuration, and it resets the endpoint of every peer with `address`
  and `port` to the configured one, a roamed endpoint too.
- `private-key` and `preshared-key` of WireGuard are secret and never
  served. A replace of an interface or a peer without them removes them:
  the router refuses an interface without a private key, a peer without
  its preshared key loses it.

## Schema

- When VyOS defines a node more than once, the first definition's
  constraints decide the type. If a later one widens them, the type is
  narrower than the router's and such a value is left out as unknown.
- Leaves are secret by name. OSPF's `md5-key` and the firewall's
  `maxmind-license-key` are secrets the name does not tell, and are
  served.
- What the router's `numeric` and address validators take beyond plain
  decimals and the forms of `net/netip` is not known; such values are left
  out as unknown.

## Other

- A configuration read fails if the router returns a modeled JSON member
  or a list entry twice.
- The fake router's `OnQuery` is a field read by its handlers; tests must
  set it before the first request.
- `lab/vyos-vm.py build` leaves the API key in its console log.
- Lab VMs on one segment (QEMU multicast socket) hear their own frames:
  each sees itself as an LLDP neighbour on eth1.
- lldpd of VyOS 2026.11.26-0016-rolling goes on announcing a port
  description after the interface's description is deleted, until it
  restarts; `TestLabLLDP` then fails. The lab tests change no description
  on lab2.
