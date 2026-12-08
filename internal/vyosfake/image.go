package vyosfake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// imageState is the system images of the router.
type imageState struct {
	// names are the images it holds; def the one it boots next, running the
	// one it runs.
	names        []string
	def, running string
	// at names the image of each URL an image can be added from.
	at      map[string]string
	reboots int
	// scheduled is the minutes of the reboot scheduled last, 0 for none,
	// and when it is due.
	scheduled int
	due       time.Time
}

// images is the image state, with the router's version as its one image
// until an image is added. The caller holds r.mu.
func (r *Router) images() *imageState {
	if r.system == nil {
		r.system = &imageState{names: []string{r.version}, def: r.version, running: r.version, at: map[string]string{}}
	}
	return r.system
}

// SetImageURL makes url an ISO image that installs as name.
func (r *Router) SetImageURL(url, name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.images().at[url] = name
}

// Images returns the images the router holds, the one it boots next and
// the one it runs.
func (r *Router) Images() (names []string, def, running string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	im := r.images()
	return slices.Clone(im.names), im.def, im.running
}

// ScheduledReboot returns the minutes of the reboot scheduled last, 0 for
// none.
func (r *Router) ScheduledReboot() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.images().scheduled
}

// Reboots returns how often the router was rebooted.
func (r *Router) Reboots() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.images().reboots
}

func (r *Router) image(w http.ResponseWriter, body []byte) {
	var q struct{ Op, URL, Name string }
	if err := json.Unmarshal(body, &q); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	im := r.images()
	switch q.Op {
	case "show":
		rows := [][]string{{"Name", "Default boot", "Running"}}
		for _, n := range im.names {
			rows = append(rows, []string{n, yes(n == im.def), yes(n == im.running)})
		}
		succeed(w, tabulate(rows))
	case "add":
		name, ok := im.at[q.URL]
		if !ok {
			fail(w, http.StatusBadRequest, "The image cannot be fetched from: "+q.URL)
			return
		}
		if r.OnImage != nil {
			if err := r.OnImage(q.URL); err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if !slices.Contains(im.names, name) {
			im.names = append(im.names, name)
		}
		im.def = name
		if r.DropImage {
			drop(w)
			return
		}
		succeed(w, "Image "+name+" was installed\n")
	case "set_default":
		if !slices.Contains(im.names, q.Name) {
			fail(w, http.StatusBadRequest, "The image "+q.Name+" does not exist")
			return
		}
		if q.Name == im.def {
			fail(w, http.StatusBadRequest, `The image "`+q.Name+`" already configured as default`)
			return
		}
		im.def = q.Name
		succeed(w, "Default boot image has been set to "+q.Name+"\n")
	case "delete":
		if !slices.Contains(im.names, q.Name) || q.Name == im.def || q.Name == im.running {
			fail(w, http.StatusBadRequest, "The image "+q.Name+" cannot be deleted")
			return
		}
		im.names = slices.DeleteFunc(im.names, func(n string) bool { return n == q.Name })
		succeed(w, "The image "+q.Name+" was deleted\n")
	default:
		fail(w, http.StatusBadRequest, "'"+q.Op+"' is not a valid operation")
	}
}

func (r *Router) reboot(w http.ResponseWriter, body []byte) {
	var q struct {
		Op   string
		Path []string
	}
	if err := json.Unmarshal(body, &q); err != nil || q.Op != "reboot" {
		fail(w, http.StatusBadRequest, "the fake takes the op reboot only")
		return
	}
	im := r.images()
	if len(q.Path) == 2 && q.Path[0] == "in" {
		minutes, err := strconv.Atoi(q.Path[1])
		if err != nil || minutes <= 0 {
			fail(w, http.StatusBadRequest, "Incorrect format! Use Minutes")
			return
		}
		im.scheduled, im.due = minutes, time.Now().Add(time.Duration(minutes)*time.Minute)
		succeed(w, "")
		return
	}
	if slices.Equal(q.Path, []string{"cancel"}) {
		if im.scheduled == 0 {
			succeed(w, "Reboot or poweroff is not scheduled\n")
			return
		}
		im.scheduled = 0
		succeed(w, "")
		return
	}
	if !slices.Equal(q.Path, []string{"now"}) {
		fail(w, http.StatusBadRequest, "Invalid command: reboot "+strings.Join(q.Path, " "))
		return
	}
	im.reboots++
	im.running = im.def
	// As the router answers while it goes down.
	fail(w, http.StatusBadRequest, "\n")
}

// shownReboot is what "show reboot" prints, for a router in UTC.
func (r *Router) shownReboot() string {
	im := r.images()
	if im.scheduled == 0 {
		return "Reboot or poweroff is not scheduled\n"
	}
	return "Reboot is scheduled " + im.due.UTC().Format(time.DateTime) + "\n"
}

func yes(b bool) string {
	if b {
		return "Yes"
	}
	return ""
}

// tabulate writes rows as Python's tabulate does by default: the first row
// as titles, a rule of dashes, columns two blanks apart.
func tabulate(rows [][]string) string {
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], len(cell))
		}
	}
	var b strings.Builder
	line := func(cells []string) {
		for i, cell := range cells {
			if i > 0 {
				b.WriteString("  ")
			}
			fmt.Fprintf(&b, "%-*s", widths[i], cell)
		}
		b.WriteString("\n")
	}
	line(rows[0])
	rule := make([]string, len(widths))
	for i, w := range widths {
		rule[i] = strings.Repeat("-", w)
	}
	line(rule)
	for _, row := range rows[1:] {
		line(row)
	}
	return b.String()
}
