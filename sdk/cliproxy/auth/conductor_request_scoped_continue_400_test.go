package auth

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// OpenAI rejects audio input on some ChatGPT plans for a model other plans
// accept; the 400 is specific to the credential, not the request.
const continue400AudioBody = `{"error":{"code":"invalid_value","message":"Audio input is not supported by this model.","param":"input","type":"invalid_request_error"}}`

// credentialPool is a Manager with four Codex OAuth credentials serving one model.
type credentialPool struct {
	m     *Manager
	ids   []string
	model string
}

// newCredentialPool registers four credentials; reject(i) is the error the
// credential at index i returns, or nil when it accepts the request.
func newCredentialPool(t *testing.T, name string, rules []internalconfig.RequestScopedErrorRule, reject func(i int) error, attempted *[]string) *credentialPool {
	t.Helper()
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	p := &credentialPool{m: NewManager(nil, nil, nil), model: "gpt-continue-" + name}
	p.m.SetConfig(&internalconfig.Config{
		OAuthRequestScopedErrors: map[string][]internalconfig.RequestScopedErrorRule{"codex": rules},
	})
	p.m.SetRetryConfig(5, 0, 0)
	reg := registry.GetGlobalRegistry()
	index := map[string]int{}
	for i := 0; i < 4; i++ {
		auth := &Auth{
			ID:         fmt.Sprintf("continue-%s-%d", name, i),
			Provider:   "codex",
			Status:     StatusActive,
			Attributes: map[string]string{"auth_kind": "oauth"},
		}
		index[auth.ID] = i
		p.ids = append(p.ids, auth.ID)
		reg.RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: p.model}})
		authID := auth.ID
		t.Cleanup(func() { reg.UnregisterClient(authID) })
		if _, err := p.m.Register(context.Background(), auth); err != nil {
			t.Fatalf("register %s: %v", auth.ID, err)
		}
	}
	p.m.RegisterExecutor(&mockCustomErrorExecutor{
		identifier: "codex",
		executeFn: func(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			*attempted = append(*attempted, auth.ID)
			if err := reject(index[auth.ID]); err != nil {
				return cliproxyexecutor.Response{}, err
			}
			return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
		},
	})
	return p
}

func (p *credentialPool) execute() error {
	_, err := p.m.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{Model: p.model}, cliproxyexecutor.Options{})
	return err
}

func (p *credentialPool) blocked(t *testing.T, id string) bool {
	t.Helper()
	auth, ok := p.m.GetByID(id)
	if !ok {
		t.Fatalf("credential %s not registered", id)
	}
	blocked, _, _ := isAuthBlockedForModelForRequest(context.Background(), auth, p.model, time.Now(), nil)
	return blocked
}

func audioRejection(accepting int) func(int) error {
	return func(i int) error {
		if i == accepting {
			return nil
		}
		return customStatusError{code: http.StatusBadRequest, msg: continue400AudioBody}
	}
}

// A 400 matched by a continue rule moves the request to the next credential
// until one accepts it, trying each credential once.
func TestRequestScopedContinue400FailsOverToAcceptingCredential(t *testing.T) {
	rules := []internalconfig.RequestScopedErrorRule{
		{Status: http.StatusBadRequest, Match: []string{"Audio input is not supported"}, Action: RequestScopedActionContinue},
	}
	var attempted []string
	p := newCredentialPool(t, "audio-rule", rules, audioRejection(3), &attempted)
	if err := p.execute(); err != nil {
		t.Fatalf("request failed after attempts %v: %v", attempted, err)
	}
	if got := attempted[len(attempted)-1]; got != p.ids[3] {
		t.Fatalf("last attempt = %s, want the accepting credential", got)
	}
	seen := map[string]bool{}
	for _, id := range attempted {
		if seen[id] {
			t.Fatalf("credential %s attempted twice before reaching the accepting one: %v", id, attempted)
		}
		seen[id] = true
	}
}

// Without a rule, a 400 is a request error and ends the request on the first credential.
func TestUnmatched400StopsOnFirstCredential(t *testing.T) {
	var attempted []string
	p := newCredentialPool(t, "audio-none", nil, audioRejection(3), &attempted)
	_ = p.execute()
	if len(attempted) != 1 {
		t.Fatalf("attempts = %v, want exactly one", attempted)
	}
}

// A bodyless 403 (the executor reports it as "status 403") matched by a
// continue rule fails over without benching the credential; a 403 that
// carries an upstream error body is not matched and still benches it.
func TestRequestScopedContinueBodyless403DoesNotBenchCredential(t *testing.T) {
	rules := []internalconfig.RequestScopedErrorRule{
		{Status: http.StatusForbidden, MatchRegexr: []string{"^status 403$"}, Action: RequestScopedActionContinue},
	}
	for _, tc := range []struct {
		name        string
		msg         string
		wantBenched bool
	}{
		{name: "bodyless", msg: "status 403", wantBenched: false},
		{name: "with-body", msg: `{"error":{"code":"account_deactivated","message":"deactivated"}}`, wantBenched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempted []string
			p := newCredentialPool(t, "403-"+tc.name, rules, func(i int) error {
				if len(attempted) == 1 {
					return customStatusError{code: http.StatusForbidden, msg: tc.msg}
				}
				return nil
			}, &attempted)
			if err := p.execute(); err != nil {
				t.Fatalf("request failed after attempts %v: %v", attempted, err)
			}
			if len(attempted) != 2 {
				t.Fatalf("attempts = %v, want the 403 then one failover", attempted)
			}
			if got := p.blocked(t, attempted[0]); got != tc.wantBenched {
				t.Fatalf("credential that returned the 403 blocked = %v, want %v", got, tc.wantBenched)
			}
		})
	}
}
