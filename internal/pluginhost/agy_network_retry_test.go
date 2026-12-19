package pluginhost

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizePluginTransientNetworkError(t *testing.T) {
	orig := errors.New("There was a network issue connecting to the server, please try again.")
	got := normalizePluginTransientNetworkError(orig)
	var sc interface{ StatusCode() int }
	if !errors.As(got, &sc) || sc.StatusCode() != http.StatusBadGateway {
		t.Fatalf("expected retryable 502 error, got %T (%v)", got, got)
	}

	normal := errors.New("invalid request parameter")
	if gotNormal := normalizePluginTransientNetworkError(normal); gotNormal != normal {
		t.Fatalf("expected unrelated error untouched, got %v", gotNormal)
	}
}

func TestTransientNetworkErrorFromPayload(t *testing.T) {
	shortErr := []byte(`{"error":{"message":"There was a network issue connecting to the server, please try again."}}`)
	err := transientNetworkErrorFromPayload(shortErr)
	var sc interface{ StatusCode() int }
	if err == nil || !errors.As(err, &sc) || sc.StatusCode() != http.StatusBadGateway {
		t.Fatalf("expected 502 for short transient network error payload, got %v", err)
	}

	longProse := []byte(strings.Repeat("a", 600) + " There was a network issue connecting to the server, please try again.")
	if errLong := transientNetworkErrorFromPayload(longProse); errLong != nil {
		t.Fatalf("expected long prose payload not to be flagged, got %v", errLong)
	}
}
