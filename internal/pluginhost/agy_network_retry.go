package pluginhost

import (
	"net/http"
	"strings"
)

const agyTransientNetworkIssuePhrase = "there was a network issue connecting to the server"

// pluginRetryableStatusError surfaces upstream transient failures as retryable HTTP status errors
// so auth/conductor retry & failover logic treats them identically to HTTP 502 responses.
type pluginRetryableStatusError struct {
	code int
	msg  string
}

func (e *pluginRetryableStatusError) Error() string {
	return e.msg
}

func (e *pluginRetryableStatusError) StatusCode() int {
	if e == nil || e.code <= 0 {
		return http.StatusBadGateway
	}
	return e.code
}

func isAgyTransientNetworkIssueText(s string) bool {
	if s == "" {
		return false
	}
	return strings.Contains(strings.ToLower(s), agyTransientNetworkIssuePhrase)
}

func isAgyTransientNetworkIssuePayload(payload []byte) bool {
	// Guard against false positives in legitimate long prose or code discussing the error string.
	if len(payload) == 0 || len(payload) > 512 {
		return false
	}
	return isAgyTransientNetworkIssueText(string(payload))
}

func normalizePluginTransientNetworkError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := err.(*pluginRetryableStatusError); ok {
		return err
	}
	if isAgyTransientNetworkIssueText(err.Error()) {
		return &pluginRetryableStatusError{
			code: http.StatusBadGateway,
			msg:  err.Error(),
		}
	}
	return err
}

func transientNetworkErrorFromPayload(payload []byte) error {
	if !isAgyTransientNetworkIssuePayload(payload) {
		return nil
	}
	msg := strings.TrimSpace(string(payload))
	return &pluginRetryableStatusError{
		code: http.StatusBadGateway,
		msg:  "upstream transient network issue: " + msg,
	}
}
