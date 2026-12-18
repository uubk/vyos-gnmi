package vyosapi_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/uubk/vyos-gnmi/v2/vyosapi"
)

func TestImages(t *testing.T) {
	ctx := context.Background()
	r, c := setup(t, `{}`)
	const url, next = "https://example.org/next.iso", "2026.12.01-0001-rolling"
	r.SetImageURL(url, next)
	if err := c.AddImage(ctx, url); err != nil {
		t.Fatal(err)
	}
	got, err := c.Images(ctx)
	want := []vyosapi.Image{{Name: version, Running: true}, {Name: next, Default: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after the add: %+v %v, want %+v", got, err, want)
	}
	if err := c.SetDefaultImage(ctx, version); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Images(ctx); !got[0].Default || got[1].Default {
		t.Errorf("after setting the default: %+v", got)
	}
	var e *vyosapi.Error
	if err := c.SetDefaultImage(ctx, "none"); !errors.As(err, &e) || e.Status != http.StatusBadRequest {
		t.Errorf("an image the router lacks: %v", err)
	}
	if err := c.AddImage(ctx, "https://example.org/none.iso"); !errors.As(err, &e) || e.Status != http.StatusBadRequest {
		t.Errorf("an image that cannot be fetched: %v", err)
	}
	if err := c.Reboot(ctx, 5); err != nil || r.Reboots() != 0 || r.ScheduledReboot() != 5 {
		t.Errorf("reboot in 5 minutes: %v, %d reboots, scheduled in %d", err, r.Reboots(), r.ScheduledReboot())
	}
	if err := c.Reboot(ctx, 0); err != nil || r.Reboots() != 1 {
		t.Errorf("reboot: %v, %d reboots", err, r.Reboots())
	}
}
