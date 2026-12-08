package vyosapi

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

const (
	pingAll = `PING 192.0.2.1 (192.0.2.1) 56(84) bytes of data.
64 bytes from 192.0.2.1: icmp_seq=1 ttl=63 time=0.512 ms
64 bytes from 192.0.2.1: icmp_seq=2 ttl=63 time=1.25 ms

--- 192.0.2.1 ping statistics ---
2 packets transmitted, 2 received, 0% packet loss, time 1001ms
rtt min/avg/max/mdev = 0.512/0.881/1.250/0.369 ms
`
	pingNamed = `PING one.example (198.51.100.7) 56(84) bytes of data.
64 bytes from host.example (198.51.100.7): icmp_seq=3 ttl=57 time=10.2 ms

--- one.example ping statistics ---
3 packets transmitted, 1 received, +1 errors, 66.6667% packet loss, time 2003ms
rtt min/avg/max/mdev = 10.200/10.200/10.200/0.000 ms
`
	pingNone = `PING 2001:db8::1 (2001:db8::1) 56 data bytes
From 2001:db8::ff icmp_seq=1 Destination unreachable: Address unreachable

--- 2001:db8::1 ping statistics ---
1 packets transmitted, 0 received, +1 errors, 100% packet loss, time 0ms
`
)

func TestParsePing(t *testing.T) {
	ms := func(f float64) time.Duration { return time.Duration(f * float64(time.Millisecond)) }
	for _, c := range []struct {
		name, text string
		want       *Pinged
	}{
		{"all replied", pingAll, &Pinged{
			Replies: []PingReply{{Source: "192.0.2.1", Bytes: 64, Sequence: 1, TTL: 63, Time: ms(0.512)}, {Source: "192.0.2.1", Bytes: 64, Sequence: 2, TTL: 63, Time: ms(1.25)}},
			Sent:    2, Received: 2, Min: ms(0.512), Avg: ms(0.881), Max: ms(1.25), StdDev: ms(0.369),
		}},
		{"a name and errors", pingNamed, &Pinged{
			Replies: []PingReply{{Source: "198.51.100.7", Bytes: 64, Sequence: 3, TTL: 57, Time: ms(10.2)}},
			Sent:    3, Received: 1, Min: ms(10.2), Avg: ms(10.2), Max: ms(10.2),
		}},
		{"no reply", pingNone, &Pinged{Sent: 1}},
	} {
		got, err := parsePing(c.text)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	if _, err := parsePing("ping: connect: Network is unreachable\n"); !errors.Is(err, ErrUnknownOutput) {
		t.Errorf("no summary: %v", err)
	}
}

func TestParseMTR(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       *Traced
	}{
		{"hops", `{'report': {'mtr': {'src': 'vyos', 'dst': '192.0.2.9', 'tos': 0, 'tests': 1, 'psize': '64', 'bitpattern': '0x00'}, 'hubs': [` +
			`{'count': 1, 'host': '10.0.0.1', 'Loss%': 0.0, 'Snt': 1, 'Last': 0.48, 'Avg': 0.48, 'Best': 0.48, 'Wrst': 0.48, 'StDev': 0.0}, ` +
			`{'count': 2, 'host': '???', 'Loss%': 100.0, 'Snt': 1, 'Last': 0.0, 'Avg': 0.0, 'Best': 0.0, 'Wrst': 0.0, 'StDev': 0.0}, ` +
			`{'count': 3, 'host': "o'brien.example", 'Loss%': 0.0, 'Snt': 1, 'Last': 12.5, 'Avg': 12.5, 'Best': 12.5, 'Wrst': 12.5, 'StDev': 0.0}]}}` + "\n",
			&Traced{Destination: "192.0.2.9", PacketSize: 64, Hops: []Hop{
				{TTL: 1, Host: "10.0.0.1", RTT: 480 * time.Microsecond},
				{TTL: 2, Lost: true},
				{TTL: 3, Host: "o'brien.example", RTT: 12500 * time.Microsecond},
			}}},
		{"counts as strings, escapes", `{'report': {'mtr': {'dst': 'r\xe9seau\\x', 'psize': 64}, 'hubs': [{'count': '1', 'host': 'a\'b', 'Loss%': 100.0, 'Last': 0.0}]}}`,
			&Traced{Destination: "réseau\\x", PacketSize: 64, Hops: []Hop{{TTL: 1, Host: "a'b", Lost: true}}}},
	} {
		got, err := parseMTR(c.text)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	for _, text := range []string{"Unknown host: x.example", `{'report': 'unterminated}`, `{'report': [}`, ""} {
		if _, err := parseMTR(text); !errors.Is(err, ErrUnknownOutput) {
			t.Errorf("%q: %v", text, err)
		}
	}
}
