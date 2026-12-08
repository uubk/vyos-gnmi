package vyosapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Columns of the table of system images, and the cell that says yes.
const (
	columnName    = "Name"
	columnDefault = "Default boot"
	columnRunning = "Running"
	yes           = "Yes"
)

// Image is a system image the router holds.
type Image struct {
	Name string
	// Default says that the router boots it next, Running that it runs it.
	Default, Running bool
}

// Images returns the system images the router holds.
func (c *Client) Images(ctx context.Context) ([]Image, error) {
	raw, err := c.post(ctx, "/image", map[string]string{"op": "show"})
	if err != nil {
		return nil, fmt.Errorf("system images: %w", err)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, errors.New("system images: the answer is no text")
	}
	rows, ok := Table(text)
	if !ok {
		return nil, errors.New("system images: the answer is no table")
	}
	images := make([]Image, 0, len(rows))
	for _, r := range rows {
		if r[columnName] == "" {
			return nil, errors.New("system images: a row has no name")
		}
		images = append(images, Image{Name: r[columnName], Default: r[columnDefault] == yes, Running: r[columnRunning] == yes})
	}
	return images, nil
}

// AddImage has the router download the ISO image at url and install it,
// which also makes it the image the router boots next. The router answers
// once that is done; it refuses with an *Error.
func (c *Client) AddImage(ctx context.Context, url string) error {
	if _, err := c.postWith(ctx, c.slow, "/image", map[string]string{"op": "add", "url": url}); err != nil {
		return fmt.Errorf("add system image: %w", err)
	}
	return nil
}

// SetDefaultImage makes the router boot the image of the name next.
func (c *Client) SetDefaultImage(ctx context.Context, name string) error {
	if _, err := c.post(ctx, "/image", map[string]string{"op": "set_default", "name": name}); err != nil {
		return fmt.Errorf("set the default system image: %w", err)
	}
	return nil
}

// DeleteImage deletes the image of the name, which the router neither runs
// nor boots next.
func (c *Client) DeleteImage(ctx context.Context, name string) error {
	if _, err := c.post(ctx, "/image", map[string]string{"op": "delete", "name": name}); err != nil {
		return fmt.Errorf("delete the system image %s: %w", name, err)
	}
	return nil
}

// Reboot reboots the router in the minutes, now when 0.
func (c *Client) Reboot(ctx context.Context, minutes int) error {
	path := []string{"now"}
	if minutes > 0 {
		path = []string{"in", strconv.Itoa(minutes)}
	}
	_, err := c.post(ctx, "/reboot", map[string]any{"op": "reboot", "path": path})
	// VyOS 2026.11.26-0016-rolling answers a reboot now with 400 and a
	// blank error as it goes down.
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusBadRequest && strings.TrimSpace(apiErr.Message) == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reboot: %w", err)
	}
	return nil
}

// CancelReboot cancels the reboot or poweroff the router has scheduled.
func (c *Client) CancelReboot(ctx context.Context) error {
	if _, err := c.post(ctx, "/reboot", map[string]any{"op": "reboot", "path": []string{"cancel"}}); err != nil {
		return fmt.Errorf("cancel the reboot: %w", err)
	}
	return nil
}

// What "show reboot" prints, followed by the time for a scheduled one.
const (
	rebootScheduled   = "Reboot is scheduled "
	poweroffScheduled = "Poweroff is scheduled "
	nothingScheduled  = "Reboot or poweroff is not scheduled"
)

// Shutdown is a reboot or poweroff the router has scheduled.
type Shutdown struct {
	At       time.Time
	Poweroff bool
}

// ScheduledShutdown returns the reboot or poweroff the router has
// scheduled, nil for none. The router tells the time in its time zone,
// loc.
func (c *Client) ScheduledShutdown(ctx context.Context, loc *time.Location) (*Shutdown, error) {
	text, err := c.Show(ctx, []string{"reboot"})
	if err != nil {
		return nil, err
	}
	line := strings.TrimSpace(text)
	if line == nothingScheduled {
		return nil, nil
	}
	s := &Shutdown{}
	shown, ok := strings.CutPrefix(line, rebootScheduled)
	if !ok {
		shown, ok = strings.CutPrefix(line, poweroffScheduled)
		s.Poweroff = true
	}
	if !ok {
		return nil, fmt.Errorf("show reboot: %q is no schedule", line)
	}
	naive, err := time.Parse(time.DateTime, shown)
	if err != nil {
		return nil, fmt.Errorf("show reboot: %w", err)
	}
	// powerctrl.py of VyOS 2026.11.26-0016-rolling shifts the time by the
	// offset of the zone now, not by the one at that time.
	_, offset := time.Now().In(loc).Zone()
	s.At = naive.Add(-time.Duration(offset) * time.Second)
	return s, nil
}
