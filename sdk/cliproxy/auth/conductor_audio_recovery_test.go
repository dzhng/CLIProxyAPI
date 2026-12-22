package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const audioRecoveryBody = `{"model":"m","input":[` +
	`{"type":"message","role":"user","content":[{"type":"input_text","text":"listen"},{"type":"input_audio","audio_url":"data:audio/wav;base64,AAAA"}]},` +
	`{"type":"function_call_output","call_id":"a","output":"plain"},` +
	`{"type":"custom_tool_call_output","call_id":"b","output":[{"type":"input_audio","audio_url":"data:audio/wav;base64,BBBB"},{"type":"input_text","text":"done"}]}]}`

type audioAttempt struct {
	index    int
	hasAudio bool
}

type audioStreamExecutor struct {
	mockCustomErrorExecutor
	try func(auth *Auth, req cliproxyexecutor.Request) error
}

// ExecuteStream reports failures as the Codex executor does: inside the stream,
// before any output.
func (e *audioStreamExecutor) ExecuteStream(_ context.Context, auth *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	ch := make(chan cliproxyexecutor.StreamChunk, 1)
	if err := e.try(auth, req); err != nil {
		ch <- cliproxyexecutor.StreamChunk{Err: err}
	} else {
		ch <- cliproxyexecutor.StreamChunk{Payload: []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")}
	}
	close(ch)
	return &cliproxyexecutor.StreamResult{Chunks: ch}, nil
}

func TestAudioRecovery(t *testing.T) {
	previousDelay := audioTransientRetryDelay
	audioTransientRetryDelay = time.Millisecond
	t.Cleanup(func() { audioTransientRetryDelay = previousDelay })

	rules := []internalconfig.RequestScopedErrorRule{
		{Status: http.StatusBadRequest, Match: []string{audioUnsupportedMessage}, Action: RequestScopedActionContinue},
	}
	const accepting = 2
	dropped := errors.New("websocket: close 1006 (abnormal closure): unexpected EOF")
	audio400 := customStatusError{code: http.StatusBadRequest, msg: continue400AudioBody}
	other400 := customStatusError{code: http.StatusBadRequest, msg: `{"error":{"message":"bad input","type":"invalid_request_error"}}`}

	for _, tc := range []struct {
		name string
		// proError is what the audio-capable account returns on its nth audio attempt.
		proError      func(n int) error
		otherError    error
		wantErr       bool
		wantWithAudio bool
	}{
		{name: "dropped-connection-retries-with-audio", proError: func(n int) error {
			if n == 1 {
				return dropped
			}
			return nil
		}, otherError: audio400, wantWithAudio: true},
		{name: "nobody-accepts-audio-drops-it", proError: func(int) error { return audio400 }, otherError: audio400},
		{name: "persistent-drops-fall-back", proError: func(int) error { return dropped }, otherError: audio400},
		{name: "unrelated-400-is-returned", proError: func(int) error { return other400 }, otherError: other400, wantErr: true, wantWithAudio: true},
	} {
		for _, stream := range []bool{false, true} {
			mode := "execute"
			if stream {
				mode = "stream"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				var ignored []string
				p := newCredentialPool(t, tc.name+mode, rules, nil, &ignored)
				var attempts []audioAttempt
				proCalls := 0
				try := func(auth *Auth, req cliproxyexecutor.Request) error {
					index := 0
					for i, id := range p.ids {
						if id == auth.ID {
							index = i
						}
					}
					hasAudio := strings.Contains(string(req.Payload), `"input_audio"`)
					attempts = append(attempts, audioAttempt{index, hasAudio})
					if !hasAudio {
						return nil
					}
					if index == accepting {
						proCalls++
						return tc.proError(proCalls)
					}
					return tc.otherError
				}
				p.m.RegisterExecutor(&audioStreamExecutor{
					mockCustomErrorExecutor: mockCustomErrorExecutor{identifier: "codex", executeFn: func(_ context.Context, auth *Auth, req cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
						return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, try(auth, req)
					}},
					try: try,
				})
				body := []byte(audioRecoveryBody)
				req := cliproxyexecutor.Request{Model: p.model, Payload: body}
				opts := cliproxyexecutor.Options{Stream: stream, OriginalRequest: body, SourceFormat: sdktranslator.FormatOpenAIResponse}
				var err error
				if stream {
					var result *cliproxyexecutor.StreamResult
					if result, err = p.m.ExecuteStream(context.Background(), []string{"codex"}, req, opts); err == nil {
						for chunk := range result.Chunks {
							if chunk.Err != nil {
								err = chunk.Err
							}
						}
					}
				} else {
					_, err = p.m.Execute(context.Background(), []string{"codex"}, req, opts)
				}
				if (err != nil) != tc.wantErr {
					t.Fatalf("err = %v, wantErr %v; attempts %v", err, tc.wantErr, attempts)
				}
				if last := attempts[len(attempts)-1]; last.hasAudio != tc.wantWithAudio {
					t.Fatalf("last attempt had audio = %v, want %v; attempts %v", last.hasAudio, tc.wantWithAudio, attempts)
				}
				if string(body) != audioRecoveryBody {
					t.Fatal("caller's request body was modified")
				}
			})
		}
	}
}

func TestOmitResponsesInputAudioKeepsEverythingElse(t *testing.T) {
	out, count := omitResponsesInputAudio([]byte(audioRecoveryBody))
	if count != 2 || !ojson.ValidBytes(out) || strings.Contains(string(out), "audio_url") {
		t.Fatalf("count = %d, out = %s", count, out)
	}
	for path, want := range map[string]string{
		"input.0.content.0.text": "listen",
		"input.0.content.1.type": "input_text",
		"input.1.output":         "plain",
		"input.2.output.0.type":  "input_text",
		"input.2.output.1.text":  "done",
		"input.2.call_id":        "b",
	} {
		if got := ojson.GetBytes(out, path).String(); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
}
