// Package labtest runs the gateway against a real router. The tests are
// skipped unless VYOS_LAB_URL and VYOS_LAB_KEY name one.
package labtest

import (
	"crypto/tls"
	"net/http"
	"os"
	"testing"
	"time"
)

const (
	envURL = "VYOS_LAB_URL"
	envKey = "VYOS_LAB_KEY"
)

// Router returns the URL and the API key of the lab router, and skips the
// test when they are not set.
func Router(t testing.TB) (url, key string) {
	t.Helper()
	url, key = os.Getenv(envURL), os.Getenv(envKey)
	if url == "" || key == "" {
		t.Skipf("%s and %s are not set", envURL, envKey)
	}
	return url, key
}

// Client returns an HTTP client for a lab router, whose certificate is
// self-signed.
func Client(timeout time.Duration) *http.Client {
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // a lab router with a self-signed certificate
	return &http.Client{Transport: transport, Timeout: timeout}
}
