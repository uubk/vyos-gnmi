// Package statetest holds made-up answers of a router's state queries, for
// the tests of the packages that read and serve them.
package statetest

// Routes of family inet as ShowRoute lists them: two static candidates and
// one of BGP for one prefix, a connected route, and an object without a
// prefix.
const (
	RouteStatic    = `{"prefix":"198.51.100.0/24","prefix_len":24,"protocol":"static","selected":true,"installed":true,"distance":1,"metric":0,"table":254,"vrf_name":"default","uptime":"00:01:02","internal_flags":8,"nexthops":[{"ip":"192.0.2.1","afi":"ipv4","interface_name":"eth0","interface_index":2,"active":true,"fib":true,"weight":1,"flags":3},{"ip":"192.0.2.2","afi":"ipv4","interface_name":"eth1","active":true,"weight":1}]}`
	RouteBGP       = `{"prefix":"198.51.100.0/24","prefix_len":24,"protocol":"bgp","distance":20,"metric":5,"table":254,"vrf_name":"default","nexthops":[{"ip":"192.0.2.9","afi":"ipv4","active":true,"weight":1}]}`
	RouteConnected = `{"prefix":"192.0.2.0/24","prefix_len":24,"protocol":"connected","selected":true,"installed":true,"distance":0,"metric":0,"table":254,"vrf_name":"default","nexthops":[{"directly_connected":true,"interface_name":"eth0","active":true,"fib":true}]}`
	RouteStatic2   = `{"prefix":"198.51.100.0/24","prefix_len":24,"protocol":"static","distance":5,"metric":0,"table":7,"nexthops":[]}`
	RouteNoPrefix  = `{"protocol":"kernel"}`
	// RouteSummary is the answer of ShowSummaryRoute to the four routes.
	RouteSummary = `{"routes":[{"type":"static","rib":2,"fib":1,"fib_off_loaded":0,"fib_trapped":0},{"type":"connected","rib":1,"fib":1,"fib_off_loaded":0,"fib_trapped":0}],"routes_total":4,"routes_total_fib":2}`
)

// BGP as ShowSummaryBgp and ShowNeighborsBgp answer: a session that is
// up, one that is down, a neighbour without its name, and the first one's
// name again.
const (
	// BGPSummaryInet is the IPv4 family of BGPSummary.
	BGPSummaryInet = `{"router_id":"192.0.2.1","as":64496,"vrf_name":"default","table_version":9,"rib_count":3,"rib_memory":400,"peer_count":2,"peers":{"192_0_2_2":{"state":"Established"}},"failed_peers":1,"displayed_peers":2,"total_peers":2,"dynamic_peers":0,"best_path":{"multi_path_relax":"false"}}`
	BGPSummary     = `{"ipv4_unicast":` + BGPSummaryInet + `}`
	BGPDown        = `{"neighbor_addr":"2001:db8::2","remote_as":64497,"local_as":64496,"bgp_state":"Active","bgp_timer_up_msec":5000,"last_reset_due_to":"Waiting for peer OPEN","connections_established":0,"connections_dropped":0,"message_stats":{"depth_inq":0,"opens_sent":0,"total_sent":0},"neighbor":"2001:db8::2"}`
	BGPUp          = `{"neighbor_addr":"192.0.2.2","remote_as":64497,"local_as":64496,"nbr_external_link":true,"hostname":"peer","bgp_state":"Established","bgp_timer_up_msec":70000,"bgp_timer_up_string":"00:01:10","bgp_timer_up_established_epoch":1795000000,"bgp_timer_last_read":3,"estimated_rtt_in_msecs":1,"port_local":179,"port_foreign":40000,"message_stats":{"depth_inq":0,"depth_outq":0,"opens_sent":1,"updates_recv":18446744073709551615,"total_recv":12},"address_family_info":{"ipv4_unicast":{"update_group_id":1,"accepted_prefix_counter":2,"sent_prefix_counter":1}},"neighbor_capabilities":{"route_refresh":"advertisedAndReceived"},"neighbor":"192.0.2.2"}`
	BGPNoKey       = `{"neighbor_addr":"192.0.2.3"}`
	BGPAgain       = `{"neighbor":"192.0.2.2","bgp_state":"Idle"}`
)

// The BGP table as ShowSummaryBgp and ShowBgp answer. Family ipv4_unicast:
// a network originated here, a prefix with a best path and a valid one
// beside it, and a prefix whose one path is not valid. Family
// ipv6_unicast: a prefix with a global and a link-local next hop.
const (
	// BGPTableSummaryInet6 is the IPv6 family of BGPTableSummary.
	BGPTableSummaryInet6 = `{"router_id":"192.0.2.1","as":64496,"vrf_name":"default","table_version":3,"rib_count":1,"rib_memory":160,"peer_count":1,"failed_peers":0,"displayed_peers":1,"total_peers":1,"dynamic_peers":0}`
	BGPTableSummary      = `{"ipv4_unicast":{"router_id":"192.0.2.1","as":64496,"vrf_name":"default","table_version":7,"rib_count":3,"rib_memory":480,"peer_count":2,"failed_peers":0,"displayed_peers":2,"total_peers":2,"dynamic_peers":0},"ipv6_unicast":` + BGPTableSummaryInet6 + `}`
	BGPTableInet         = `[` +
		`{"valid":true,"bestpath":true,"selection_reason":"First path received","path_from":"external","prefix":"198.51.100.0","prefix_len":24,"network":"198.51.100.0/24","version":1,"metric":0,"weight":32768,"peer_id":"(unspec)","path":"","origin":"IGP","nexthops":[{"ip":"0.0.0.0","hostname":"router","afi":"ipv4","used":true}],"route_key":"198.51.100.0/24"},` +
		`{"valid":true,"bestpath":true,"selection_reason":"AS Path","path_from":"external","prefix":"203.0.113.0","prefix_len":24,"network":"203.0.113.0/24","version":5,"metric":0,"weight":0,"peer_id":"192.0.2.2","path":"64497","origin":"IGP","nexthops":[{"ip":"192.0.2.2","hostname":"peer-a","afi":"ipv4","used":true}],"route_key":"203.0.113.0/24"},` +
		`{"valid":true,"path_from":"external","prefix":"203.0.113.0","prefix_len":24,"network":"203.0.113.0/24","version":5,"metric":10,"weight":0,"peer_id":"192.0.2.3","path":"64498 64499","origin":"incomplete","nexthops":[{"ip":"192.0.2.3","hostname":"peer-b","afi":"ipv4","used":true}],"route_key":"203.0.113.0/24"},` +
		`{"path_from":"external","prefix":"192.0.2.128","prefix_len":25,"network":"192.0.2.128/25","version":7,"metric":0,"loc_prf":200,"weight":0,"peer_id":"192.0.2.2","path":"64497","origin":"IGP","nexthops":[{"ip":"192.0.2.250","hostname":"peer-a","afi":"ipv4","used":true}],"route_key":"192.0.2.128/25"}` +
		`]`
	BGPTableInet6 = `[{"valid":true,"bestpath":true,"selection_reason":"First path received","path_from":"external","prefix":"2001:db8:100::","prefix_len":48,"network":"2001:db8:100::/48","version":3,"metric":0,"weight":0,"peer_id":"2001:db8::2","path":"64497","origin":"IGP","nexthops":[{"ip":"2001:db8::2","hostname":"peer-a","afi":"ipv6","scope":"global","link_local_only":false,"length":32},{"ip":"fe80::2","hostname":"peer-a","afi":"ipv6","scope":"link-local","used":true}],"route_key":"2001:db8:100::/48"}]`
)

// The system as ShowVersion, ShowUptime, ShowSummaryCpu, ShowMemory and
// ShowStorage answer: empty strings, a load with three digits, and a size
// beyond 53 bits.
const (
	SystemVersion = `{"version":"2026.11.26-0016-rolling","flavor":"generic","built_by":"builder@example.net","built_on":"Thu 26 Nov 2026 00:16 UTC","build_uuid":"00000000-0000-4000-8000-000000000000","build_git":"","build_branch":"","release_train":"rolling","architecture":"amd64","build_type":"release","build_comment":"","bugtracker_url":"https://example.net/bugs","documentation_url":"https://example.net/docs","project_news_url":"https://example.net/news","support_url":"https://example.net/support","system_arch":"x86_64","system_type":"bare metal","boot_via":"installed image","hardware_vendor":"Example","hardware_model":"Router 1","hardware_serial":"","hardware_uuid":"00000000-0000-4000-8000-000000000009","secure_boot":"enabled","secure_boot_detail":"enabled"}`
	SystemUptime  = `{"uptime":"1d 2h 3m 4s","load_average":{"1":0.105,"5":1.5,"15":0.0}}`
	SystemCPU     = `{"count":4,"models":["CPU A","CPU B"]}`
	SystemMemory  = `{"total":18446744073709551615,"free":2,"used":3,"buffers":4,"cached":5}`
	SystemStorage = `{"filesystem":"/dev/sda3","size":8000000000,"used":760217600,"avail":6979321856,"use_percentage":"10"}`
)

// IPsec as ShowConnectionsIpsec and ShowSaIpsec answer. The API writes
// the names of the SAs in snake case and every value of an SA as text.
const (
	// IPsecConnUp is a site-to-site connection that is up, IPsecConnDown
	// one whose peer does not answer, IPsecConnRemote a remote-access
	// profile.
	IPsecConnUp     = `{"ike_connection_name":"SITE-B","ike_connection_state":"up","ike_remote_address":["198.51.100.2"],"ike_proposal":{"cipher":"AES","mode":"CBC","key_size":"256","hash":"HMAC_SHA2_256_128","dh":"MODP_2048"},"local_id":"198.51.100.1","remote_id":"198.51.100.2","version":"IKEv2","ppk":"none/no","children":[{"name":"SITE-B-tunnel-1","state":"up","local_ts":["192.0.2.0/25"],"remote_ts":["192.0.2.128/25"],"dpd_action":"start","close_action":"none","sa":{"name":"SITE-B-tunnel-1","uniqueid":"3"},"esp_proposal":{"cipher":"AES","mode":"CBC","key_size":"256","hash":"HMAC_SHA2_256_128","dh":null}}]}`
	IPsecConnDown   = `{"ike_connection_name":"DEAD","ike_connection_state":"down","ike_remote_address":["198.51.100.9"],"ike_proposal":{},"local_id":"198.51.100.1","remote_id":"198.51.100.9","version":"IKEv2","ppk":"none/no","children":[{"name":"DEAD-tunnel-1","state":"down","local_ts":["192.0.2.0/25"],"remote_ts":["203.0.113.0/24"],"dpd_action":"start","close_action":"none","sa":{},"esp_proposal":{}}]}`
	IPsecConnRemote = `{"ike_connection_name":"ra-USERS","ike_connection_state":"up","ike_remote_address":["%any"],"ike_proposal":{"cipher":"AES","mode":"CBC","key_size":"256","hash":"HMAC_SHA2_256_128","dh":"MODP_2048"},"local_id":"vpn.example.net","remote_id":null,"version":"IKEv2","ppk":"none/no","children":[{"name":"USERS-client","state":"up","local_ts":["0.0.0.0/0"],"remote_ts":["dynamic"],"dpd_action":"none","close_action":"none","sa":{},"esp_proposal":{}}]}`
	// IPsecSAUp is the SA of SITE-B with one child that carried traffic,
	// IPsecSARemote a remote-access session of a user, IPsecSAConnecting
	// the attempt to reach the peer of DEAD.
	IPsecSAUp         = `{"site_b":{"uniqueid":"10","version":"2","state":"ESTABLISHED","local_host":"198.51.100.1","local_port":"4500","local_id":"198.51.100.1","remote_host":"198.51.100.2","remote_port":"4500","remote_id":"198.51.100.2","initiator":"yes","initiator_spi":"efe075f9518bf412","responder_spi":"edb33584ef258951","nat_remote":"yes","encr_alg":"AES_CBC","encr_keysize":"256","integ_alg":"HMAC_SHA2_256_128","prf_alg":"PRF_HMAC_SHA2_256","dh_group":"MODP_2048","established":"300","rekey_time":"26774","child_sas":{"site_b_tunnel_1_3":{"name":"SITE-B-tunnel-1","uniqueid":"3","reqid":"1","state":"INSTALLED","mode":"TUNNEL","protocol":"ESP","encap":"yes","spi_in":"c48ff0bd","spi_out":"c1a318a4","encr_alg":"AES_CBC","encr_keysize":"256","integ_alg":"HMAC_SHA2_256_128","bytes_in":"18446744073709551615","packets_in":"3","use_in":"10","bytes_out":"252","packets_out":"3","use_out":"10","rekey_time":"3122","life_time":"3570","install_time":"200","local_ts":["192.0.2.0/25"],"remote_ts":["192.0.2.128/25"]}}}}`
	IPsecSARemote     = `{"ra_users":{"uniqueid":"9","version":"2","state":"ESTABLISHED","local_host":"198.51.100.1","local_port":"4500","local_id":"vpn.example.net","remote_host":"203.0.113.7","remote_port":"51000","remote_id":"203.0.113.7","remote_eap_id":"alice","remote_vips":["192.0.2.130"],"nat_remote":"yes","nat_any":"yes","initiator_spi":"90ca84a2e9cf176f","responder_spi":"20fb9a3f58cab28e","encr_alg":"AES_CBC","encr_keysize":"256","integ_alg":"HMAC_SHA2_256_128","prf_alg":"PRF_HMAC_SHA2_256","dh_group":"MODP_2048","established":"60","reauth_time":"900","child_sas":{"users_client_4":{"name":"USERS-client","uniqueid":"4","reqid":"2","state":"INSTALLED","mode":"TUNNEL","protocol":"ESP","encap":"yes","spi_in":"c6dae408","spi_out":"c760e127","encr_alg":"AES_GCM_16","encr_keysize":"256","bytes_in":"168","packets_in":"2","bytes_out":"0","packets_out":"0","install_time":"60","local_ts":["0.0.0.0/0"],"remote_ts":["192.0.2.130/32"]}}}}`
	IPsecSAConnecting = `{"dead":{"uniqueid":"8","version":"2","state":"CONNECTING","local_host":"198.51.100.1","local_port":"500","local_id":"%any","remote_host":"198.51.100.9","remote_port":"500","remote_id":"%any","initiator":"yes","initiator_spi":"29a0fe7a9556c3ac","responder_spi":"0000000000000000","tasks_active":["IKE_VENDOR","IKE_INIT"],"child_sas":{}}}`
)

// The IPsec answers whole.
const (
	IPsecConnections = `[` + IPsecConnUp + `,` + IPsecConnDown + `,` + IPsecConnRemote + `]`
	IPsecSAs         = `[` + IPsecSAUp + `,` + IPsecSARemote + `,` + IPsecSAConnecting + `]`
)

// The DHCP server as ShowServerPoolStatisticsDhcp, ShowServerLeasesDhcp
// and ShowServerStaticMappingsDhcp answer, the leases as the sources of
// VyOS 2026.11.26-0016-rolling build them: times as floats, "-" for no
// host name or MAC, and for inet6 a delegated prefix beside an address.
const (
	DHCPPools    = `[{"pool":"LAN","size":100,"leases":2,"available":98,"use_percentage":2}]`
	DHCPLease    = `{"ip":"192.0.2.100","state":"active","pool":"LAN","domain":"example.net","end":1795986400.0,"origin":"local","hostname":"host-a","mac":"00:00:5e:00:53:10","start":1795900000.0,"remaining":"23:59:04"}`
	DHCPLeaseOld = `{"ip":"192.0.2.20","state":"expired","pool":"LAN","domain":"","end":null,"origin":"local","hostname":"-","mac":"-","start":1795800000.5,"remaining":"0:00:00"}`
	DHCPLeases   = `[` + DHCPLease + `,` + DHCPLeaseOld + `]`
	DHCPStatic   = `[{"pool":"LAN","subnet":"192.0.2.0/24","boot_file_name":"","client_classes":[],"hostname":"printer","next_server":"0.0.0.0","option_data":[],"server_hostname":"","ip":"192.0.2.50","mac":"00:00:5e:00:53:50"}]`

	DHCPPools6  = `[{"pool":"LAN6","size":256,"leases":2,"available":254,"use_percentage":1}]`
	DHCPLease6  = `{"ip":"2001:db8::100","state":"active","pool":"LAN6","domain":"","end":1795907200.0,"origin":"local","hostname":"-","mac":"-","last_communication":1795900000.0,"duid":"00:04:00:00:00:00:00:00:40:00:80:00:00:00:00:00:00:02","type":"IA_NA","remaining":"1:59:45"}`
	DHCPLeasePD = `{"ip":"2001:db8:100::/56","state":"active","pool":"LAN6","domain":"","end":1795907200.0,"origin":"local","hostname":"cpe","mac":"00:00:5e:00:53:11","last_communication":1795900000.0,"duid":"00:03:00:01:00:00:5e:00:53:11","type":"IA_PD","remaining":"1:59:45"}`
	DHCPLeases6 = `[` + DHCPLeasePD + `,` + DHCPLease6 + `]`
	DHCPStatic6 = `[{"pool":"LAN6","subnet":"2001:db8::/64","client_classes":[],"duid":"00:01:00:01:2f:00:00:01:02:00:00:00:00:50","hostname":"printer","ip_addresses":["2001:db8::50"],"option_data":[],"prefixes":["2001:db8:200::/56"],"ip":null,"mac":null}]`
)

// The leases as "show dhcp server leases" and "show dhcpv6 server leases"
// of VyOS 2026.11.26-0016-rolling print them.
const (
	DHCPLeaseTable = "IP Address    MAC address        State    Lease start          Lease expiration     Remaining       Pool    Hostname    Origin\n" +
		"------------  -----------------  -------  -------------------  -------------------  --------------  ------  ----------  --------\n" +
		"192.0.2.100   00:00:5e:00:53:10  active   2026-11-28 15:00:00  2026-11-29 15:00:00  23:00:00        LAN     host-a      local\n" +
		"192.0.2.20    -                  active   2026-11-28 12:00:00  2026-11-30 12:00:00  1 day, 0:00:10  LAN     -           local\n"
	DHCPLeaseTable6 = "IPv6 address       MAC address        State    Last communication    Lease expiration     Remaining    Pool    Hostname    Type    DUID\n" +
		"-----------------  -----------------  -------  --------------------  -------------------  -----------  ------  ----------  ------  -----------------------------------------------------\n" +
		"2001:db8::100      -                  active   2026-11-28 16:00:00   2026-11-28 18:00:00  1:30:00      LAN6    -           IA_NA   00:04:00:00:00:00:00:00:40:00:80:00:00:00:00:00:00:02\n" +
		"2001:db8:100::/56  00:00:5e:00:53:11  active   2026-11-28 16:00:00   2026-11-28 18:00:00  1:30:00      LAN6    cpe         IA_PD   00:03:00:01:00:00:5e:00:53:11\n"
)

// WireGuard as ShowSummaryInterfaces with intf_type "wireguard" answers,
// and the summary of wg0 as "show interfaces wireguard wg0 summary"
// prints it, made up from interfaces_wireguard.py and hurry.filesize: a
// peer with traffic both ways and a keepalive, one over IPv6 whose
// handshake is a day old, and one that never had a handshake.
const (
	WireGuardInterfaces = `[{"ifname":"wg0","oper_state":"unknown","admin_state":"up","addr":["10.0.0.1/24"],"description":"NAC","mtu":1420,"mac":"n/a","vrf":"default"}]`
	WireGuardKey        = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	WireGuardSummary    = "interface: wg0\n" +
		"  description: NAC\n" +
		"  address: 10.0.0.1/24\n" +
		"  public key: " + WireGuardKey + "\n" +
		"  private key: (hidden)\n" +
		"  listening port: 51820\n" +
		"\n" +
		"  peer: laptop\n" +
		"    public key: AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=\n" +
		"    latest handshake: 0:01:05\n" +
		"    status: active\n" +
		"    endpoint: 198.51.100.7:40123\n" +
		"    allowed ips: 10.0.0.2/32, fd00::2/128\n" +
		"    transfer: 3 MB received, 532 bytes sent\n" +
		"    persistent keepalive: every 25 seconds\n" +
		"\n" +
		"  peer: phone\n" +
		"    public key: AwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwM=\n" +
		"    latest handshake: 1 day, 2:00:00\n" +
		"    status: inactive\n" +
		"    endpoint: [2001:db8::7]:51820\n" +
		"    allowed ips: 10.0.0.3/32\n" +
		"    transfer: 1 KB received, 1 byte sent\n" +
		"\n" +
		"  peer: tablet\n" +
		"    public key: BAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQ=\n" +
		"    allowed ips: 10.0.0.4/32\n" +
		"\n\n"
)
