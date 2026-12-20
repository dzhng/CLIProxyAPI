package auth

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// quotaProbeMinRemaining keeps short quota backoffs out of the probe. Only a
// cooldown that would still block the credential this long is worth checking
// against the provider's usage endpoint; shorter ones simply expire.
const quotaProbeMinRemaining = 15 * time.Minute

// QuotaProbeWanted reports whether a credential's routing state may be stale
// after the provider resets its limits early, so a read-only usage probe is
// worth sending. That is the case while a long quota cooldown is active, or
// while the stored Codex snapshot says the included plan is used up (the
// snapshot only refreshes from responses, which an unpicked credential never
// gets).
func QuotaProbeWanted(auth *Auth, now time.Time) bool {
	if auth == nil || auth.Disabled || auth.Status == StatusDisabled {
		return false
	}
	if quotaCooldownActiveFor(auth, now, quotaProbeMinRemaining) {
		return true
	}
	return planQuotaProviderKind("", auth) == "codex" && codexPlanWindowExhausted(auth.Quota.Signals)
}

// ApplyQuotaProbe stores a probed quota snapshot on a credential. When
// recovered is true and a quota cooldown is still active, the cooldown is
// released the same way the management quota reset releases it. It reports
// whether a cooldown was released.
func (m *Manager) ApplyQuotaProbe(ctx context.Context, authID string, headers http.Header, recovered bool) (bool, error) {
	if m == nil {
		return false, nil
	}
	authID = strings.TrimSpace(authID)
	now := time.Now()
	releaseMutation := m.lockAuthMutation(authID)
	m.mu.Lock()
	auth, ok := m.auths[authID]
	if !ok || auth == nil {
		m.mu.Unlock()
		releaseMutation()
		return false, nil
	}
	if auth.Quota.ObserveResponseHeadersForProvider(auth.Provider, headers, now) {
		for _, state := range auth.ModelStates {
			if state != nil && len(state.Quota.Signals) > 0 {
				state.Quota.ObserveResponseHeadersForProvider(auth.Provider, headers, now)
			}
		}
		auth.Generation++
		auth.UpdatedAt = now
	}
	release := recovered && quotaCooldownActiveFor(auth, now, 0)
	m.mu.Unlock()
	releaseMutation()
	if !release {
		return false, nil
	}
	updated, _, errReset := m.ResetQuota(ctx, authID)
	if errReset != nil {
		return false, errReset
	}
	return updated != nil, nil
}

// quotaCooldownActiveFor reports whether the credential or one of its models
// carries a quota cooldown that blocks it for at least minRemaining more.
func quotaCooldownActiveFor(auth *Auth, now time.Time, minRemaining time.Duration) bool {
	if quotaStateBlocksFor(auth.Quota, now, minRemaining) {
		return true
	}
	for _, state := range auth.ModelStates {
		if state != nil && quotaStateBlocksFor(state.Quota, now, minRemaining) {
			return true
		}
	}
	return false
}

func quotaStateBlocksFor(q QuotaState, now time.Time, minRemaining time.Duration) bool {
	if !q.Exceeded || (q.Reason != "quota" && q.Reason != "credential_quota") {
		return false
	}
	return q.NextRecoverAt.IsZero() || q.NextRecoverAt.After(now.Add(minRemaining))
}
