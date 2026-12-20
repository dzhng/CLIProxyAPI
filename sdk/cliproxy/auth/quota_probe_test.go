package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func registerQuotaProbeAuth(t *testing.T, m *Manager, id string, recoverIn time.Duration) {
	t.Helper()
	next := time.Now().Add(recoverIn)
	cooldown := QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: next, BackoffLevel: 1}
	cooldown.Signals = map[string]string{"X-Codex-Limit-Reached": "true", "X-Codex-Primary-Used-Percent": "100"}
	if _, err := m.Register(context.Background(), &Auth{
		ID:             id,
		Provider:       "codex",
		Status:         StatusError,
		StatusMessage:  "quota exhausted",
		Unavailable:    true,
		NextRetryAfter: next,
		Quota:          cooldown,
		ModelStates: map[string]*ModelState{
			"gpt-6.3-astra": {
				Status:         StatusError,
				Unavailable:    true,
				NextRetryAfter: next,
				Quota:          QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: next, BackoffLevel: 1},
				UpdatedAt:      time.Now(),
			},
		},
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
}

func freshCodexHeaders() http.Header {
	h := http.Header{}
	h.Set("X-Codex-Limit-Reached", "false")
	h.Set("X-Codex-Primary-Used-Percent", "0")
	h.Set("X-Codex-Primary-Window-Minutes", "10080")
	return h
}

// After an early upstream reset, a probe that says usage is allowed again
// releases a cooldown that would otherwise last days, and refreshes the plan
// snapshot so plan-quota routing stops treating the credential as used up.
func TestPlanQuotaProbeReleasesStaleCooldown(t *testing.T) {
	m := NewManager(nil, nil, nil)
	registerQuotaProbeAuth(t, m, "codex-probe.json", 100*time.Hour)
	auth, _ := m.GetByID("codex-probe.json")
	if !QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("long quota cooldown should want a probe")
	}

	released, err := m.ApplyQuotaProbe(context.Background(), "codex-probe.json", freshCodexHeaders(), false)
	if err != nil || released {
		t.Fatalf("not-recovered probe: released=%v err=%v", released, err)
	}
	auth, _ = m.GetByID("codex-probe.json")
	if !quotaCooldownActiveFor(auth, time.Now(), 0) {
		t.Fatal("cooldown released without a recovered probe")
	}
	if codexPlanWindowExhausted(auth.Quota.Signals) {
		t.Fatalf("plan snapshot not refreshed: %v", auth.Quota.Signals)
	}

	released, err = m.ApplyQuotaProbe(context.Background(), "codex-probe.json", freshCodexHeaders(), true)
	if err != nil || !released {
		t.Fatalf("recovered probe: released=%v err=%v", released, err)
	}
	auth, _ = m.GetByID("codex-probe.json")
	if quotaCooldownActiveFor(auth, time.Now(), 0) {
		t.Fatal("cooldown still active after recovered probe")
	}
	if QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("released credential still wants a probe")
	}
	state := auth.ModelStates["gpt-6.3-astra"]
	if auth.Unavailable || state.Unavailable || state.NextRetryAfter.After(time.Now()) {
		t.Fatalf("credential still blocked: auth unavailable=%v model unavailable=%v retry=%v", auth.Unavailable, state.Unavailable, state.NextRetryAfter)
	}
}

// Short quota backoffs expire on their own and are not probed.
func TestPlanQuotaProbeSkipsShortCooldown(t *testing.T) {
	m := NewManager(nil, nil, nil)
	registerQuotaProbeAuth(t, m, "codex-short.json", 5*time.Minute)
	auth, _ := m.GetByID("codex-short.json")
	auth.Quota.Signals = nil
	if QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("short cooldown should not be probed")
	}
}

// A credential whose stored snapshot says the plan is used up wants a probe
// even without a cooldown: nothing else would refresh that snapshot.
func TestPlanQuotaProbeWantedForExhaustedSnapshot(t *testing.T) {
	auth := &Auth{ID: "codex-snap.json", Provider: "codex", Quota: QuotaState{Signals: map[string]string{"X-Codex-Primary-Used-Percent": "100"}}}
	if !QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("exhausted plan snapshot should want a probe")
	}
	auth.Quota.Signals = map[string]string{"X-Codex-Primary-Used-Percent": "40"}
	if QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("healthy credential should not be probed")
	}
	auth.Disabled = true
	auth.Quota.Signals = map[string]string{"X-Codex-Primary-Used-Percent": "100"}
	if QuotaProbeWanted(auth, time.Now()) {
		t.Fatal("disabled credential should not be probed")
	}
}
