package helps

import "testing"

func TestPlanQuotaCodexUsageProbeExhausted(t *testing.T) {
	body := []byte(`{"plan_type":"pro","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_after_seconds":400000,"reset_at":1798000000},"secondary_window":null},"credits":{"has_credits":false,"unlimited":false,"balance":"0"}}`)
	headers, recovered := ParseCodexUsageProbe(body)
	if recovered {
		t.Fatal("exhausted usage reported as recovered")
	}
	want := map[string]string{
		"X-Codex-Limit-Reached":          "true",
		"X-Codex-Primary-Used-Percent":   "100",
		"X-Codex-Primary-Window-Minutes": "10080",
		"X-Codex-Plan-Type":              "pro",
		"X-Codex-Credits-Has-Credits":    "false",
	}
	for name, value := range want {
		if got := headers.Get(name); got != value {
			t.Fatalf("%s = %q, want %q (headers %v)", name, got, value, headers)
		}
	}
	if got := headers.Get("X-Codex-Secondary-Used-Percent"); got != "" {
		t.Fatalf("null secondary window produced %q", got)
	}
}

func TestPlanQuotaCodexUsageProbeRecovered(t *testing.T) {
	body := []byte(`{"plan_type":"prolite","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_after_seconds":604800,"reset_at":1798600000}}}`)
	headers, recovered := ParseCodexUsageProbe(body)
	if !recovered {
		t.Fatal("fresh usage not reported as recovered")
	}
	if got := headers.Get("X-Codex-Primary-Used-Percent"); got != "0" {
		t.Fatalf("used percent = %q, want 0", got)
	}
	if got := headers.Get("X-Codex-Limit-Reached"); got != "false" {
		t.Fatalf("limit reached = %q, want false", got)
	}
}

// Recovery needs both booleans spelled out; anything less keeps the cooldown.
func TestPlanQuotaCodexUsageProbeAmbiguousIsNotRecovery(t *testing.T) {
	for name, body := range map[string]string{
		"missing limit_reached": `{"rate_limit":{"allowed":true}}`,
		"string booleans":       `{"rate_limit":{"allowed":"true","limit_reached":"false"}}`,
		"allowed but reached":   `{"rate_limit":{"allowed":true,"limit_reached":true}}`,
		"no rate limit":         `{"plan_type":"pro"}`,
		"not json":              `<html>`,
	} {
		if _, recovered := ParseCodexUsageProbe([]byte(body)); recovered {
			t.Fatalf("%s: reported as recovered", name)
		}
	}
}
