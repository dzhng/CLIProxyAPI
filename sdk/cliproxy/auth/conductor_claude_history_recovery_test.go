package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const foreignHistory403Body = `{"type":"error","error":{"type":"permission_error","message":"This conversation can't be continued in this organization. Sign in to the other organization where it was used, use that organization's API key, or start a new conversation."}}`

const claudeHistoryBody = `{"model":"m","messages":[` +
	`{"role":"user","content":"hi"},` +
	`{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"FOREIGN1"},{"type":"tool_use","id":"a","name":"x","input":{"signature":"keep"}}]},` +
	`{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"done"}]},` +
	`{"role":"assistant","content":[{"type":"redacted_thinking","data":"FOREIGN2"}]},` +
	`{"role":"user","content":"go on"}]}`

func resetRefusedClaudeThinking(t *testing.T) {
	t.Helper()
	reset := func() {
		refusedClaudeThinking.Lock()
		clear(refusedClaudeThinking.seen)
		refusedClaudeThinking.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func TestClaudeForeignHistory(t *testing.T) {
	foreign := customStatusError{code: http.StatusForbidden, msg: foreignHistory403Body}
	denied := customStatusError{code: http.StatusForbidden, msg: `{"type":"error","error":{"type":"permission_error","message":"account disabled"}}`}

	for _, tc := range []struct {
		name string
		// respond is one credential's answer to a request that does or does not carry foreign thinking.
		respond      func(index int, hasForeign bool) error
		wantErr      bool
		wantAttempts int
		wantForeign  bool // the last attempt still carried the original history
		wantBlocked  bool
	}{
		{name: "owner-accepts-unchanged", respond: func(index int, _ bool) error {
			if index == 3 {
				return nil
			}
			return foreign
		}, wantAttempts: -1, wantForeign: true},
		{name: "nobody-accepts-drops-thinking", respond: func(_ int, hasForeign bool) error {
			if hasForeign {
				return foreign
			}
			return nil
		}, wantAttempts: 5},
		{name: "still-refused-stops", respond: func(int, bool) error { return foreign }, wantErr: true, wantAttempts: 8},
		{name: "other-403-still-cools", respond: func(int, bool) error { return denied }, wantErr: true, wantAttempts: 4, wantForeign: true, wantBlocked: true},
	} {
		for _, stream := range []bool{false, true} {
			mode := "execute"
			if stream {
				mode = "stream"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				resetRefusedClaudeThinking(t)
				var ignored []string
				p := newCredentialPool(t, tc.name+mode, nil, nil, &ignored)
				var attempts []bool
				try := func(auth *Auth, req cliproxyexecutor.Request) error {
					index := 0
					for i, id := range p.ids {
						if id == auth.ID {
							index = i
						}
					}
					hasForeign := strings.Contains(string(req.Payload), "FOREIGN")
					attempts = append(attempts, hasForeign)
					return tc.respond(index, hasForeign)
				}
				p.m.RegisterExecutor(&audioStreamExecutor{
					mockCustomErrorExecutor: mockCustomErrorExecutor{identifier: "codex", executeFn: func(_ context.Context, auth *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
						return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, try(auth, req)
					}},
					try: try,
				})
				body := []byte(claudeHistoryBody)
				send := func() error {
					req := cliproxyexecutor.Request{Model: p.model, Payload: body}
					opts := cliproxyexecutor.Options{Stream: stream, OriginalRequest: body, SourceFormat: sdktranslator.FormatClaude}
					if !stream {
						_, err := p.m.Execute(context.Background(), []string{"codex"}, req, opts)
						return err
					}
					result, err := p.m.ExecuteStream(context.Background(), []string{"codex"}, req, opts)
					if err != nil {
						return err
					}
					for chunk := range result.Chunks {
						if chunk.Err != nil {
							err = chunk.Err
						}
					}
					return err
				}
				err := send()
				if (err != nil) != tc.wantErr {
					t.Fatalf("err = %v, wantErr %v; attempts %v", err, tc.wantErr, attempts)
				}
				if tc.wantAttempts >= 0 && len(attempts) != tc.wantAttempts {
					t.Fatalf("attempts = %v, want %d", attempts, tc.wantAttempts)
				}
				if last := attempts[len(attempts)-1]; last != tc.wantForeign {
					t.Fatalf("last attempt carried foreign thinking = %v, want %v; attempts %v", last, tc.wantForeign, attempts)
				}
				for _, id := range p.ids {
					if got := p.blocked(t, id); got != tc.wantBlocked {
						t.Fatalf("credential %s blocked = %v, want %v", id, got, tc.wantBlocked)
					}
				}
				if string(body) != claudeHistoryBody {
					t.Fatal("caller's request body was modified")
				}
				if tc.name == "nobody-accepts-drops-thinking" {
					attempts = nil
					if err := send(); err != nil || len(attempts) != 1 || attempts[0] {
						t.Fatalf("next turn: err = %v, attempts %v; want one attempt without foreign thinking", err, attempts)
					}
				}
			})
		}
	}
}

func TestOmitClaudeThinkingKeepsEverythingElse(t *testing.T) {
	out, count := omitClaudeThinking([]byte(claudeHistoryBody), func(string) bool { return true })
	if count != 2 || !ojson.ValidBytes(out) || strings.Contains(string(out), "FOREIGN") {
		t.Fatalf("count = %d, out = %s", count, out)
	}
	for path, want := range map[string]string{
		"messages.#":                           "4",
		"messages.1.content.#":                 "1",
		"messages.1.content.0.input.signature": "keep",
		"messages.2.content.0.tool_use_id":     "a",
		"messages.3.content":                   "go on",
	} {
		if got := ojson.GetBytes(out, path).String(); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	partial, count := omitClaudeThinking([]byte(claudeHistoryBody), func(s string) bool { return s == "FOREIGN2" })
	if count != 1 || !strings.Contains(string(partial), "FOREIGN1") {
		t.Fatalf("partial drop: count = %d, out = %s", count, partial)
	}
}
