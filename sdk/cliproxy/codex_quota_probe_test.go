package cliproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// The probe reads usage only for blocked Codex credentials, at most once per
// interval, with a GET, and releases the cooldown when usage is allowed again.
func TestPlanQuotaProbePollerReleasesCooldown(t *testing.T) {
	var mu sync.Mutex
	var requests []recordedManualResetRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, recordedManualResetRequest{method: r.Method, path: r.URL.Path, header: r.Header.Clone()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_after_seconds":604800,"reset_at":1798600000}}}`))
	}))
	defer srv.Close()
	prevURL := codexUsageURL
	codexUsageURL = srv.URL + "/backend-api/wham/usage"
	t.Cleanup(func() { codexUsageURL = prevURL })

	next := time.Now().Add(100 * time.Hour)
	manager := coreauth.NewManager(nil, nil, nil)
	blocked := &coreauth.Auth{
		ID: "codex-blocked.json", Provider: "codex", Unavailable: true, NextRetryAfter: next,
		Metadata: map[string]any{"access_token": "blocked-token", "account_id": "acct-1"},
		Quota:    coreauth.QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: next},
	}
	healthy := &coreauth.Auth{ID: "codex-healthy.json", Provider: "codex", Metadata: map[string]any{"access_token": "healthy-token"}}
	for _, a := range []*coreauth.Auth{blocked, healthy} {
		if _, err := manager.Register(context.Background(), a); err != nil {
			t.Fatalf("Register(%s): %v", a.ID, err)
		}
	}
	svc := &Service{coreManager: manager}
	probed := map[string]time.Time{}
	svc.probeCodexQuotas(context.Background(), probed)
	svc.probeCodexQuotas(context.Background(), probed) // within the interval: no second read

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want one read for the blocked credential", len(requests))
	}
	req := requests[0]
	if req.method != http.MethodGet || req.path != "/backend-api/wham/usage" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	if got := req.header.Get("Authorization"); got != "Bearer blocked-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := req.header.Get("Chatgpt-Account-Id"); got != "acct-1" {
		t.Fatalf("Chatgpt-Account-Id = %q", got)
	}
	got, _ := manager.GetByID(blocked.ID)
	if got.Quota.Exceeded || got.Quota.NextRecoverAt.After(time.Now()) {
		t.Fatalf("cooldown not released: %+v", got.Quota)
	}
}
