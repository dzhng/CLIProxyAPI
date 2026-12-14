package auth

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const (
	continue429OverloadBody = `{"error":{"message":"Our servers are currently overloaded.","type":"server_is_overloaded","code":"server_is_overloaded"}}`
	continue429RouteBody    = `{"detail":"Rate limit exceeded","error":{"code":"route_rate_limit_exceeded","message":"Rate limit exceeded"}}`
)

// executeContinue429Pool runs one request against four Codex OAuth credentials
// with request-retry 5 and no max-retry-interval, returning how many upstream
// attempts the conductor made before giving up.
func executeContinue429Pool(t *testing.T, name string, pick func(attempt int) customStatusError) int {
	t.Helper()
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	m := NewManager(nil, nil, nil)
	m.SetConfig(&internalconfig.Config{
		OAuthRequestScopedErrors: map[string][]internalconfig.RequestScopedErrorRule{
			"codex": {
				{Status: http.StatusServiceUnavailable, Match: []string{"server_is_overloaded"}, Action: RequestScopedActionContinue},
				{Status: http.StatusTooManyRequests, Match: []string{"route_rate_limit_exceeded"}, Action: RequestScopedActionContinue},
			},
		},
	})
	m.SetRetryConfig(5, 0, 0)

	reg := registry.GetGlobalRegistry()
	for i := 0; i < 4; i++ {
		auth := &Auth{
			ID:         fmt.Sprintf("continue-429-%s-%d", name, i),
			Provider:   "codex",
			Status:     StatusActive,
			Attributes: map[string]string{"auth_kind": "oauth"},
		}
		reg.RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: "gpt-continue-429"}})
		authID := auth.ID
		t.Cleanup(func() { reg.UnregisterClient(authID) })
		if _, err := m.Register(context.Background(), auth); err != nil {
			t.Fatalf("register %s: %v", auth.ID, err)
		}
	}

	attempts := 0
	m.RegisterExecutor(&mockCustomErrorExecutor{
		identifier: "codex",
		executeFn: func(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			attempts++
			return cliproxyexecutor.Response{}, pick(attempts)
		},
	})
	if _, err := m.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{Model: "gpt-continue-429"}, cliproxyexecutor.Options{}); err == nil {
		t.Fatal("expected the request to fail after exhausting retries")
	}
	return attempts
}

// A 429 matched by a continue rule cools no credential, so a round that ends on
// it must start the next retry round instead of ending the request.
func TestRequestScopedContinue429KeepsRetryRounds(t *testing.T) {
	overload := customStatusError{code: http.StatusServiceUnavailable, msg: continue429OverloadBody}
	route := customStatusError{code: http.StatusTooManyRequests, msg: continue429RouteBody}
	const allRounds = 4 * 6 // four credentials, first round plus request-retry 5

	for i, tc := range []struct {
		name string
		pick func(int) customStatusError
	}{
		{name: "every attempt rate limited", pick: func(int) customStatusError { return route }},
		{name: "rounds end on rate limit", pick: func(n int) customStatusError {
			if n%4 == 0 {
				return route
			}
			return overload
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := executeContinue429Pool(t, fmt.Sprintf("case%d", i), tc.pick); got != allRounds {
				t.Fatalf("attempts = %d, want %d", got, allRounds)
			}
		})
	}
}

// An unmatched 429 is a real quota rejection: the attempted credentials keep
// their cooldown floor, so with no max-retry-interval the request stops after
// the first round.
func TestUnmatched429StillWaitsForCooldown(t *testing.T) {
	quota := customStatusError{code: http.StatusTooManyRequests, msg: `{"error":{"type":"usage_limit_reached","message":"limit"}}`}
	if got := executeContinue429Pool(t, "unmatched", func(int) customStatusError { return quota }); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
}
