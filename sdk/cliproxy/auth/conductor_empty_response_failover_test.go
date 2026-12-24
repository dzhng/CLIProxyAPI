package auth

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type undeliveredEmptyError struct{ customStatusError }

func (undeliveredEmptyError) IsRequestScoped() bool          { return true }
func (undeliveredEmptyError) AllowsCredentialFailover() bool { return true }

type emptyResponseHarness struct {
	manager *Manager
	ids     []string
	mu      sync.Mutex
	empty   map[string]bool
	order   []string
}

func newEmptyResponseHarness(t *testing.T) *emptyResponseHarness {
	t.Helper()
	previous := quotaCooldownDisabled.Load()
	quotaCooldownDisabled.Store(false)
	t.Cleanup(func() { quotaCooldownDisabled.Store(previous) })

	selector := NewSessionAffinitySelector(&RoundRobinSelector{})
	t.Cleanup(selector.Stop)
	h := &emptyResponseHarness{manager: NewManager(nil, selector, nil), empty: map[string]bool{}}
	h.manager.SetRetryConfig(5, 0, 0)
	reg := registry.GetGlobalRegistry()
	for i := range 3 {
		id := fmt.Sprintf("auth-empty-%d", i+1)
		reg.RegisterClient(id, "codex", []*registry.ModelInfo{{ID: "gpt-5.6-terra"}})
		t.Cleanup(func() { reg.UnregisterClient(id) })
		if _, err := h.manager.Register(context.Background(), &Auth{ID: id, Provider: "codex", Status: StatusActive}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
		h.ids = append(h.ids, id)
	}
	h.manager.RegisterExecutor(&customStreamMockExecutor{
		identifier: "codex",
		streamFn: func(_ context.Context, auth *Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.order = append(h.order, auth.ID)
			if h.empty[auth.ID] {
				return nil, undeliveredEmptyError{customStatusError{code: http.StatusBadGateway, msg: "stream error: upstream terminated with incomplete empty response (0 tokens)"}}
			}
			return successStreamResult(), nil
		},
	})
	return h
}

// send runs one turn of the same conversation and returns the credentials it tried.
func (h *emptyResponseHarness) send() ([]string, error) {
	h.order = nil
	result, err := h.manager.ExecuteStream(context.Background(), []string{"codex"},
		cliproxyexecutor.Request{Model: "gpt-5.6-terra"},
		cliproxyexecutor.Options{Headers: http.Header{"Session-Id": []string{"empty-response-session"}}, Metadata: map[string]any{}})
	if err == nil {
		for chunk := range result.Chunks {
			if chunk.Err != nil {
				err = chunk.Err
			}
		}
	}
	return h.order, err
}

func TestExecuteStream_EmptyResponseMovesConversationWithoutCooldown(t *testing.T) {
	h := newEmptyResponseHarness(t)
	first, err := h.send()
	if err != nil || len(first) != 1 {
		t.Fatalf("first turn tried %v, err = %v", first, err)
	}
	failing := first[0]
	h.empty[failing] = true

	second, err := h.send()
	if err != nil {
		t.Fatalf("second turn should succeed on another credential: %v", err)
	}
	if len(second) != 2 || second[0] != failing || second[1] == failing {
		t.Fatalf("second turn tried %v, want %s then another credential", second, failing)
	}

	third, err := h.send()
	if err != nil || !slices.Equal(third, second[1:]) {
		t.Fatalf("third turn tried %v, err = %v, want only %s", third, err, second[1])
	}

	auth, ok := h.manager.GetByID(failing)
	if !ok {
		t.Fatalf("credential %s disappeared", failing)
	}
	if auth.Unavailable || !auth.NextRetryAfter.IsZero() {
		t.Fatal("an empty response must not cool the credential")
	}
	for model, state := range auth.ModelStates {
		if state != nil && (state.Unavailable || !state.NextRetryAfter.IsZero()) {
			t.Fatalf("an empty response must not cool model %s", model)
		}
	}
}

func TestExecuteStream_EmptyResponseTriesEachCredentialOnce(t *testing.T) {
	h := newEmptyResponseHarness(t)
	for _, id := range h.ids {
		h.empty[id] = true
	}
	tried, err := h.send()
	if err == nil {
		t.Fatal("expected an error when every credential returns an empty response")
	}
	if got := statusCodeFromError(err); got != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", got, http.StatusBadGateway)
	}
	slices.Sort(tried)
	if !slices.Equal(tried, h.ids) {
		t.Fatalf("tried %v, want each of %v once", tried, h.ids)
	}
}
