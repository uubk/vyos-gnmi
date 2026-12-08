package vyosfake

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

const (
	pingPath       = "/ping"
	traceroutePath = "/traceroute"
)

// SetPing makes a ping of host print text. A host never set is unknown;
// a ping nobody answers, which prints " 0 received", is refused with what
// it prints, as ping exits with 1.
func (r *Router) SetPing(host, text string) { r.setProbe(pingPath, host, text) }

// SetTraceroute makes a traceroute to host print text, the Python value of
// mtr's JSON report. A host never set is unknown.
func (r *Router) SetTraceroute(host, text string) { r.setProbe(traceroutePath, host, text) }

func (r *Router) setProbe(endpoint, host, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.probed == nil {
		r.probed = map[string]string{}
	}
	r.probed[endpoint+" "+host] = text
}

// Probes returns the pings and traceroutes asked for, as "ping <host>
// count <n> [vrf <vrf>]" and "traceroute <host> [vrf <vrf>]".
func (r *Router) Probes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.probes)
}

// probe answers /ping and /traceroute as VyOS 2026.11.26-0016-rolling
// does, whose API takes a count of 1 to 10, 5 when none.
func (r *Router) probe(w http.ResponseWriter, endpoint string, body []byte) {
	var q struct {
		Op, Host, VRF string
		Count         *int
	}
	if err := json.Unmarshal(body, &q); err != nil || q.Op != strings.TrimPrefix(endpoint, "/") || q.Host == "" {
		fail(w, http.StatusUnprocessableEntity, "the fake takes the op and a host")
		return
	}
	asked := q.Op + " " + q.Host
	if endpoint == pingPath {
		count := 5
		if q.Count != nil {
			count = *q.Count
		}
		if count < 1 || count > 10 {
			fail(w, http.StatusUnprocessableEntity, "count must be between 1 and 10")
			return
		}
		asked += " count " + strconv.Itoa(count)
	}
	if q.VRF != "" {
		asked += " vrf " + q.VRF
	}
	r.probes = append(r.probes, asked)
	text, ok := r.probed[endpoint+" "+q.Host]
	if !ok {
		fail(w, http.StatusBadRequest, q.Op+": Unknown host: "+q.Host+"\n")
		return
	}
	if endpoint == pingPath && strings.Contains(text, " 0 received") {
		fail(w, http.StatusBadRequest, text)
		return
	}
	succeed(w, text)
}
