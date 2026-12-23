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

	invalidPrompt := errors.New(`invalid prompt: prompt[1]: image: invalid image/png payload: image header format "image/jpeg" does not match image/png`)
	gotFault := normalizePluginTransientNetworkError(invalidPrompt)
	var faultSC interface{ StatusCode() int }
	var reqScoped interface{ IsRequestScoped() bool }
	if !errors.As(gotFault, &faultSC) || faultSC.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 for invalid prompt error, got %T (%v)", gotFault, gotFault)
	}
	if !errors.As(gotFault, &reqScoped) || !reqScoped.IsRequestScoped() {
		t.Fatalf("expected request-scoped error for invalid prompt, got %T (%v)", gotFault, gotFault)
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
