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

// OpenAI rejects audio input on some ChatGPT plans for a model other plans
// accept; the 400 is specific to the credential, not the request.
const continue400AudioBody = `{"error":{"code":"invalid_value","message":"Audio input is not supported by this model.","param":"input","type":"invalid_request_error"}}`

// executeContinue400Pool runs one request against four Codex OAuth credentials
// where only the credential at acceptingIndex succeeds and every other credential answers the
// audio 400. It returns the credential IDs attempted, in order, and the request error.
func executeContinue400Pool(t *testing.T, name string, rules []internalconfig.RequestScopedErrorRule, acceptingIndex int) ([]string, error) {
	t.Helper()
	m := NewManager(nil, nil, nil)
	m.SetConfig(&internalconfig.Config{
		OAuthRequestScopedErrors: map[string][]internalconfig.RequestScopedErrorRule{"codex": rules},
	})
	m.SetRetryConfig(5, 0, 0)

	model := "gpt-continue-400-" + name
	reg := registry.GetGlobalRegistry()
	acceptingID := ""
	for i := 0; i < 4; i++ {
		auth := &Auth{
			ID:         fmt.Sprintf("continue-400-%s-%d", name, i),
			Provider:   "codex",
			Status:     StatusActive,
			Attributes: map[string]string{"auth_kind": "oauth"},
		}
		if i == acceptingIndex {
			acceptingID = auth.ID
		}
		reg.RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: model}})
		authID := auth.ID
		t.Cleanup(func() { reg.UnregisterClient(authID) })
		if _, err := m.Register(context.Background(), auth); err != nil {
			t.Fatalf("register %s: %v", auth.ID, err)
		}
	}

	var attempted []string
	m.RegisterExecutor(&mockCustomErrorExecutor{
		identifier: "codex",
		executeFn: func(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
			attempted = append(attempted, auth.ID)
			if auth.ID == acceptingID {
				return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
			}
			return cliproxyexecutor.Response{}, customStatusError{code: http.StatusBadRequest, msg: continue400AudioBody}
		},
	})
	_, err := m.Execute(context.Background(), []string{"codex"}, cliproxyexecutor.Request{Model: model}, cliproxyexecutor.Options{})
	return attempted, err
}

// A 400 matched by a continue rule moves the request to the next credential
// until one accepts it.
func TestRequestScopedContinue400FailsOverToAcceptingCredential(t *testing.T) {
	rules := []internalconfig.RequestScopedErrorRule{
		{Status: http.StatusBadRequest, Match: []string{"Audio input is not supported"}, Action: RequestScopedActionContinue},
	}
	attempted, err := executeContinue400Pool(t, "rule", rules, 3)
	if err != nil {
		t.Fatalf("request failed after %d attempts: %v", len(attempted), err)
	}
	if got := attempted[len(attempted)-1]; got != "continue-400-rule-3" {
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
	attempted, _ := executeContinue400Pool(t, "none", nil, 3)
	if len(attempted) != 1 {
		t.Fatalf("attempts = %v, want exactly one", attempted)
	}
}
