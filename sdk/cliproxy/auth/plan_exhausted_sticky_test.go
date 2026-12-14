package auth

import (
	"context"
	"testing"
)

// useKeepExhaustedSessions installs the setting for one serial test; parallel
// tests in the package run only after it restores the previous settings.
func useKeepExhaustedSessions(t *testing.T, keep bool) {
	t.Helper()
	previous := manualResetSettings.Load()
	t.Cleanup(func() { manualResetSettings.Store(previous) })
	settings := DefaultManualResetPrioritySettings()
	settings.KeepExhaustedSessions = keep
	ConfigureManualResetPriority(settings)
}

// A session fails over from the plan account to the credits account, then
// sends its next request with both accounts available again.
func TestPlanExhaustedStickySessionAfterFailover(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keep     bool
		wantNext string
	}{
		{name: "moves back to plan by default", keep: false, wantNext: "plan"},
		{name: "stays on credits when sticky", keep: true, wantNext: "credits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useKeepExhaustedSessions(t, tc.keep)
			selector := NewSessionAffinitySelector(&RoundRobinSelector{})
			defer selector.Stop()

			plan := quotaAuth("plan", "codex", codexSignals("10", "10080", "false", "false"))
			credits := quotaAuth("credits", "codex", codexSignals("100", "10080", "true", "true"))
			both := planQuotaSelectorAuths(selector, "codex", []*Auth{plan, credits})
			opts := sessionPickOpts("sticky-" + tc.name)
			ctx := context.Background()

			first, errFirst := selector.Pick(ctx, "codex", "gpt-5", opts, both)
			if errFirst != nil || idOf(first) != "plan" {
				t.Fatalf("first Pick() = %q, %v; want plan", idOf(first), errFirst)
			}
			// The plan account was tried and overloaded, so the retry sees only credits.
			failover, errFailover := selector.Pick(ctx, "codex", "gpt-5", opts, []*Auth{credits})
			if errFailover != nil || idOf(failover) != "credits" {
				t.Fatalf("failover Pick() = %q, %v; want credits", idOf(failover), errFailover)
			}
			next, errNext := selector.Pick(ctx, "codex", "gpt-5", opts, both)
			if errNext != nil || idOf(next) != tc.wantNext {
				t.Fatalf("next Pick() = %q, %v; want %s", idOf(next), errNext, tc.wantNext)
			}

			fresh, errFresh := selector.Pick(ctx, "codex", "gpt-5", sessionPickOpts("fresh-"+tc.name), both)
			if errFresh != nil || idOf(fresh) != "plan" {
				t.Fatalf("new session Pick() = %q, %v; want plan", idOf(fresh), errFresh)
			}
		})
	}
}

func TestPlanExhaustedStickyOnlyWidensSessionAffinityPool(t *testing.T) {
	useKeepExhaustedSessions(t, true)
	plan := quotaAuth("plan", "codex", codexSignals("10", "10080", "false", "false"))
	credits := quotaAuth("credits", "codex", codexSignals("100", "10080", "true", "true"))
	auths := []*Auth{plan, credits}

	affinity := NewSessionAffinitySelector(&RoundRobinSelector{})
	defer affinity.Stop()
	if got := planQuotaSelectorAuths(affinity, "codex", auths); len(got) != 2 {
		t.Fatalf("session-affinity pool = %d credentials, want 2", len(got))
	}
	if got := planQuotaSelectorAuths(&RoundRobinSelector{}, "codex", auths); len(got) != 1 || got[0].ID != "plan" {
		t.Fatalf("round-robin pool = %d credentials, want only plan", len(got))
	}
}
