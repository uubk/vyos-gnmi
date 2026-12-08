package vyosapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrUnknownOutput says that the router printed what is not understood.
var ErrUnknownOutput = errors.New("the router's output is not understood")

// PingReply is a reply to a ping.
type PingReply struct {
	// Source is the address that replied.
	Source               string
	Bytes, Sequence, TTL int
	Time                 time.Duration
}

// Pinged is the outcome of a ping.
type Pinged struct {
	Replies               []PingReply
	Sent, Received        int
	Min, Avg, Max, StdDev time.Duration
}

// Hop is a hop of a traceroute, probed once.
type Hop struct {
	TTL int
	// Host is who answered, by name or address; empty for nobody.
	Host string
	// Lost says that the probe was not answered.
	Lost bool
	RTT  time.Duration
}

// Traced is the outcome of a traceroute.
type Traced struct {
	// Destination is the host traced to, as it was given.
	Destination string
	PacketSize  int
	Hops        []Hop
}

// Ping pings host count times, in vrf unless it is empty, and returns the
// replies once it is done. A host the router cannot ping is an *Error.
func (c *Client) Ping(ctx context.Context, host string, count int, vrf string) (*Pinged, error) {
	q := map[string]any{"op": "ping", "host": host, "count": count}
	if vrf != "" {
		q["vrf"] = vrf
	}
	text, err := c.text(ctx, "/ping", q)
	// ping exits with 1 when no packet is answered, which the router
	// answers as a refusal that holds what ping printed.
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest {
		if p, perr := parsePing(apiErr.Message); perr == nil {
			return p, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ping %s: %w", host, err)
	}
	p, err := parsePing(text)
	if err != nil {
		return nil, fmt.Errorf("ping %s: %w", host, err)
	}
	return p, nil
}

// Traceroute traces the route to host, in vrf unless it is empty, with
// one probe per hop. A host the router cannot trace to is an *Error.
func (c *Client) Traceroute(ctx context.Context, host, vrf string) (*Traced, error) {
	q := map[string]any{"op": "traceroute", "host": host}
	if vrf != "" {
		q["vrf"] = vrf
	}
	text, err := c.text(ctx, "/traceroute", q)
	if err != nil {
		return nil, fmt.Errorf("traceroute %s: %w", host, err)
	}
	tr, err := parseMTR(text)
	if err != nil {
		return nil, fmt.Errorf("traceroute %s: %w", host, err)
	}
	return tr, nil
}

// text posts data and returns the text the router answers with.
func (c *Client) text(ctx context.Context, endpoint string, data any) (string, error) {
	raw, err := c.post(ctx, endpoint, data)
	if err != nil {
		return "", err
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return "", errors.New("the answer is no text")
	}
	return text, nil
}

var (
	// replyRE is a reply as iputils ping prints it: "64 bytes from
	// 192.0.2.1: icmp_seq=1 ttl=64 time=0.512 ms", with "name (address)"
	// for a host it resolved.
	replyRE = regexp.MustCompile(`^(\d+) bytes from (?:\S+ \((\S+)\)|(\S+)): icmp_seq=(\d+) ttl=(\d+)(?: time=([\d.]+) ms)?`)
	// sentRE is its count of packets: "5 packets transmitted, 4 received,
	// +1 errors, 20% packet loss, time 4005ms".
	sentRE = regexp.MustCompile(`^(\d+) packets transmitted, (\d+) received`)
	// rttRE is its times: "rtt min/avg/max/mdev = 0.4/0.5/0.6/0.1 ms".
	rttRE = regexp.MustCompile(`^rtt min/avg/max/mdev = ([\d.]+)/([\d.]+)/([\d.]+)/([\d.]+) ms`)
)

// parsePing reads what iputils ping prints.
func parsePing(text string) (*Pinged, error) {
	p := &Pinged{}
	summed := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if m := replyRE.FindStringSubmatch(line); m != nil {
			p.Replies = append(p.Replies, PingReply{Source: m[2] + m[3], Bytes: atoi(m[1]), Sequence: atoi(m[4]), TTL: atoi(m[5]), Time: ms(m[6])})
		} else if m := sentRE.FindStringSubmatch(line); m != nil {
			p.Sent, p.Received, summed = atoi(m[1]), atoi(m[2]), true
		} else if m := rttRE.FindStringSubmatch(line); m != nil {
			p.Min, p.Avg, p.Max, p.StdDev = ms(m[1]), ms(m[2]), ms(m[3]), ms(m[4])
		}
	}
	if !summed {
		return nil, fmt.Errorf("%w: %q", ErrUnknownOutput, strings.TrimSpace(text))
	}
	return p, nil
}

// noAnswer is the host of a hop nobody answered.
const noAnswer = "???"

// parseMTR reads the report of mtr --json, as mtr_execute.py of VyOS
// 2026.11.26-0016-rolling prints it: the Python value of the JSON.
func parseMTR(text string) (*Traced, error) {
	raw, err := pythonToJSON(strings.TrimSpace(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %w: %q", ErrUnknownOutput, err, strings.TrimSpace(text))
	}
	var r struct {
		Report struct {
			MTR struct {
				Dst   string          `json:"dst"`
				Psize json.RawMessage `json:"psize"`
			} `json:"mtr"`
			Hubs []struct {
				Count json.RawMessage `json:"count"`
				Host  string          `json:"host"`
				Loss  float64         `json:"Loss%"`
				Last  float64         `json:"Last"`
			} `json:"hubs"`
		} `json:"report"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%w: %w: %q", ErrUnknownOutput, err, strings.TrimSpace(text))
	}
	tr := &Traced{Destination: r.Report.MTR.Dst, PacketSize: number(r.Report.MTR.Psize)}
	for _, h := range r.Report.Hubs {
		hop := Hop{TTL: number(h.Count), Host: h.Host, Lost: h.Host == noAnswer || h.Loss >= 100}
		if h.Host == noAnswer {
			hop.Host = ""
		}
		if !hop.Lost {
			hop.RTT = time.Duration(h.Last * float64(time.Millisecond))
		}
		tr.Hops = append(tr.Hops, hop)
	}
	return tr, nil
}

// number is a JSON number, or a string that holds one, as versions of mtr
// differ; 0 for neither.
func number(raw json.RawMessage) int {
	n, _ := strconv.Atoi(strings.Trim(string(raw), `"`))
	return n
}

// pythonToJSON turns the repr of a Python value made of dicts, lists,
// strings, numbers, booleans and None into JSON.
func pythonToJSON(s string) ([]byte, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\'' || c == '"':
			str, n, err := pythonString(s[i:])
			if err != nil {
				return nil, err
			}
			enc, _ := json.Marshal(str)
			b.Write(enc)
			i += n
		case strings.HasPrefix(s[i:], "True"):
			b.WriteString("true")
			i += len("True")
		case strings.HasPrefix(s[i:], "False"):
			b.WriteString("false")
			i += len("False")
		case strings.HasPrefix(s[i:], "None"):
			b.WriteString("null")
			i += len("None")
		case strings.IndexByte("{}[]:,.-+eE0123456789 \t\n", c) >= 0:
			b.WriteByte(c)
			i++
		default:
			return nil, fmt.Errorf("%q at %d is no part of a Python value", c, i)
		}
	}
	if !json.Valid([]byte(b.String())) {
		return nil, errors.New("no Python value")
	}
	return []byte(b.String()), nil
}

// pythonString reads the Python string literal s starts with, and returns
// its value and length.
func pythonString(s string) (string, int, error) {
	quote := s[0]
	var b strings.Builder
	for i := 1; i < len(s); {
		c := s[i]
		switch {
		case c == quote:
			return b.String(), i + 1, nil
		case c != '\\':
			b.WriteByte(c)
			i++
		case i+1 >= len(s):
			return "", 0, errors.New("a string ends in a backslash")
		default:
			e := s[i+1]
			if r, ok := map[byte]string{'\\': `\`, '\'': `'`, '"': `"`, 'n': "\n", 't': "\t", 'r': "\r"}[e]; ok {
				b.WriteString(r)
				i += 2
				continue
			}
			width := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
			if width == 0 || i+2+width > len(s) {
				return "", 0, fmt.Errorf("the escape \\%c", e)
			}
			code, err := strconv.ParseUint(s[i+2:i+2+width], 16, 32)
			r := rune(code) //nolint:gosec // parsed to 32 bits; ValidRune refuses what wraps
			if err != nil || code > utf8.MaxRune || !utf8.ValidRune(r) {
				return "", 0, fmt.Errorf("the escape \\%c%s", e, s[i+2:i+2+width])
			}
			b.WriteRune(r)
			i += 2 + width
		}
	}
	return "", 0, errors.New("a string does not end")
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// ms is a time in milliseconds; 0 for none.
func ms(s string) time.Duration {
	f, _ := strconv.ParseFloat(s, 64)
	return time.Duration(f * float64(time.Millisecond))
}
