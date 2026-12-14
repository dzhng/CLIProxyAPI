package auth

import (
	"testing"
	"time"
)

// A reset an hour away (weight 25) boosted 8x would take almost all new
// sessions; the cap holds every credential to maxRatio times the least
// preferred one.
func TestCapPlanQuotaWeightsBoundsPreferenceRatio(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	soon := withCodexResetAt("soon", now.Add(time.Hour))
	tomorrow := withCodexResetAt("tomorrow", now.Add(24*time.Hour))
	missing := quotaAuth("missing", "codex", codexSignals("10", "10080", "false", "false"))
	weights := map[string]int64{
		soon.ID:     planResetRoutingWeight("codex", soon, now) * DefaultManualResetBoost,
		tomorrow.ID: planResetRoutingWeight("codex", tomorrow, now),
		missing.ID:  planResetRoutingWeight("codex", missing, now),
	}

	capPlanQuotaWeights(weights, 2)

	want := map[string]int64{soon.ID: 2, tomorrow.ID: 2, missing.ID: 1}
	for id, w := range want {
		if weights[id] != w {
			t.Fatalf("weights = %v, want %v", weights, want)
		}
	}
}

func TestCapPlanQuotaWeightsUnsetLeavesWeights(t *testing.T) {
	t.Parallel()
	weights := map[string]int64{"a": 200, "b": 1}
	capPlanQuotaWeights(weights, 0)
	if weights["a"] != 200 || weights["b"] != 1 {
		t.Fatalf("weights = %v, want unchanged", weights)
	}
}
