package vyosfake

import (
	"encoding/json"
	"net/http"
	"strings"
)

// SetShow makes the op-mode command "show" with the words of command
// print the text. A command never set is one the router does not have,
// except "show reboot", which tells the reboot scheduled.
func (r *Router) SetShow(command, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shows == nil {
		r.shows = map[string]string{}
	}
	r.shows[command] = text
}

// show answers /show as VyOS 2026.11.26-0016-rolling does.
func (r *Router) show(w http.ResponseWriter, body []byte) {
	var q struct {
		Op   string   `json:"op"`
		Path []string `json:"path"`
	}
	if err := json.Unmarshal(body, &q); err != nil || q.Op != "show" {
		fail(w, http.StatusBadRequest, "the fake takes the op show")
		return
	}
	command := strings.Join(q.Path, " ")
	text, ok := r.shows[command]
	if !ok && command == "reboot" {
		text, ok = r.shownReboot(), true
	}
	if !ok {
		fail(w, http.StatusBadRequest, "\n  Invalid command: show ["+strings.Join(q.Path, " ")+"]\n\n")
		return
	}
	succeed(w, text)
}
