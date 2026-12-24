package llm

import (
	"context"
	"errors"
)

// Fallback carries stable public categories only. Intentional local operation
// is a successful choice and does not represent an upstream outage.
type Fallback struct {
	Degraded       bool   `json:"degraded"`
	DegradedReason string `json:"degraded_reason,omitempty"`
}

func LocalResult(requestedAI bool) Fallback {
	if !requestedAI {
		return Fallback{DegradedReason: "local_only"}
	}
	return Fallback{Degraded: true, DegradedReason: "unconfigured"}
}

// A successful response that fails validation is an invalid response.
func Failed(err error) Fallback {
	reason := "upstream_error"
	var pe *ProviderError
	switch {
	case err == nil:
		reason = "invalid_response"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.As(err, &pe):
		switch pe.Code {
		case "missing_api_key":
			return LocalResult(true)
		case "timeout", "first_byte_timeout", "first_content_timeout":
			reason = "timeout"
		case "invalid_api_key", "insufficient_balance", "rate_limited", "upstream_unavailable", "invalid_response", "network_error", "circuit_open", "all_providers_failed", "invalid_route", "credential_changed", "local_simple_mode":
			reason = pe.Code
		}
	}
	return Fallback{Degraded: true, DegradedReason: reason}
}
