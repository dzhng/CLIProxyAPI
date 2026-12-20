package helps

import (
	"encoding/json"
	"net/http"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
)

// ParseCodexUsageProbe converts a GET /backend-api/wham/usage body into the
// X-Codex-* quota headers a Codex response carries, and reports whether the
// credential can serve again.
//
// The usage body names its windows primary_window/secondary_window and sizes
// them in limit_window_seconds, while the websocket codex.rate_limits event
// names them primary/secondary and sizes them in window_minutes. The body is
// reshaped into the event form so both paths share ParseCodexQuotaEventHeaders.
//
// recovered is true only when the body explicitly says rate_limit.allowed is
// true and rate_limit.limit_reached is false. A missing field is not recovery.
func ParseCodexUsageProbe(body []byte) (headers http.Header, recovered bool) {
	root := util.ParseGJSONBytesNoCopy(body)
	if !root.IsObject() {
		return nil, false
	}
	rate := firstCodexQuotaResult(root, "rate_limit", "rateLimit")
	if rate.IsObject() {
		allowed := firstCodexQuotaResult(rate, "allowed")
		reached := firstCodexQuotaResult(rate, "limit_reached", "limitReached")
		recovered = allowed.Type == ojson.True && reached.Type == ojson.False
	}

	// Field order matters: codexQuotaEventKind only scans the opening bytes
	// for the type discriminator, so type must be marshaled first.
	event := codexUsageEvent{
		Type:       codexRateLimitsEventType,
		RateLimits: codexUsageRateLimitsForEvent(rate),
		CodeReview: codexUsageRateLimitsForEvent(firstCodexQuotaResult(root, "code_review_rate_limit", "codeReviewRateLimit")),
		PlanType:   firstCodexQuotaResultString(root, "plan_type", "planType"),
	}
	if credits := firstCodexQuotaResult(root, "credits"); credits.IsObject() {
		event.Credits = json.RawMessage(credits.Raw)
	}
	payload, errMarshal := json.Marshal(event)
	if errMarshal != nil {
		return nil, recovered
	}
	return ParseCodexQuotaEventHeaders(payload), recovered
}

type codexUsageEvent struct {
	Type       string          `json:"type"`
	RateLimits map[string]any  `json:"rate_limits,omitempty"`
	CodeReview map[string]any  `json:"code_review_rate_limits,omitempty"`
	Credits    json.RawMessage `json:"credits,omitempty"`
	PlanType   string          `json:"plan_type,omitempty"`
}

// codexUsageRateLimitsForEvent reshapes one usage rate_limit object into the
// websocket event's rate_limits object.
func codexUsageRateLimitsForEvent(rate ojson.Result) map[string]any {
	if !rate.IsObject() {
		return nil
	}
	out := make(map[string]any)
	for _, key := range []string{"allowed", "limit_reached"} {
		if value := firstCodexQuotaResult(rate, key); value.Type == ojson.True || value.Type == ojson.False {
			out[key] = value.Type == ojson.True
		}
	}
	windows := map[string][]string{
		"primary":   {"primary_window", "primaryWindow"},
		"secondary": {"secondary_window", "secondaryWindow"},
	}
	for name, paths := range windows {
		window := firstCodexQuotaResult(rate, paths...)
		if !window.IsObject() {
			continue
		}
		reshaped := make(map[string]any)
		if used := firstCodexQuotaResult(window, "used_percent", "usedPercent"); used.Type == ojson.Number {
			reshaped["used_percent"] = used.Float()
		}
		if seconds := firstCodexQuotaResult(window, "limit_window_seconds", "limitWindowSeconds"); seconds.Type == ojson.Number && seconds.Int() >= 60 {
			reshaped["window_minutes"] = seconds.Int() / 60
		}
		if after := firstCodexQuotaResult(window, "reset_after_seconds", "resetAfterSeconds"); after.Type == ojson.Number {
			reshaped["reset_after_seconds"] = after.Int()
		}
		if at := firstCodexQuotaResult(window, "reset_at", "resetAt"); at.Type == ojson.Number {
			reshaped["reset_at"] = at.Int()
		}
		out[name] = reshaped
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
