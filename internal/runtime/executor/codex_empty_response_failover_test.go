package executor

import (
	"context"
	"errors"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

const codexEmptyIncompleteEvent = `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","output":[],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}}`

// The shape upstream sends at the start of every reasoning turn.
const codexEncryptedReasoningAddedEvent = `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"BLOB","summary":[]}}`

func allowsCredentialFailover(err error) bool {
	failoverErr, ok := errors.AsType[cliproxyexecutor.CredentialFailoverError](err)
	return ok && failoverErr.AllowsCredentialFailover()
}

func TestCodexWebsocketsExecutor_EmptyResponseBeforeDeliveryAllowsFailover(t *testing.T) {
	notified, err := executeWebsocketStreamInSession(t, codexCreatedEvent, codexInProgressEvent, codexEmptyIncompleteEvent)
	if !allowsCredentialFailover(err) {
		t.Fatalf("err = %v, want a failure another credential may retry", err)
	}
	if notified {
		t.Fatal("the downstream session must stay open for the retry")
	}
}

func TestCodexExecutor_EmptyResponseBeforeDeliveryAllowsFailover(t *testing.T) {
	server := codexSSEServer(codexCreatedEvent, codexInProgressEvent, codexEmptyIncompleteEvent)
	defer server.Close()
	req, opts := codexWebsocketRequest()
	_, err := NewCodexExecutor(codexBufferingConfig(true)).ExecuteStream(context.Background(), codexTestAuth(server.URL), req, opts)
	if !allowsCredentialFailover(err) {
		t.Fatalf("err = %v, want a failure another credential may retry", err)
	}
}

// Without buffering the handshake has already been released, so replaying the
// request on another credential would deliver two responses.
func TestCodexExecutors_EmptyResponseAfterDeliveryStaysInStream(t *testing.T) {
	frames := []string{codexCreatedEvent, codexInProgressEvent, codexEmptyIncompleteEvent}
	sse := codexSSEServer(frames...)
	defer sse.Close()
	ws := codexWebsocketServerHoldingConnection(t, frames...)
	defer ws.Close()
	cfg := codexBufferingConfig(false)

	for name, run := range map[string]func(context.Context) (*cliproxyexecutor.StreamResult, error){
		"sse": func(ctx context.Context) (*cliproxyexecutor.StreamResult, error) {
			req, opts := codexWebsocketRequest()
			return NewCodexExecutor(cfg).ExecuteStream(ctx, codexTestAuth(sse.URL), req, opts)
		},
		"websocket": func(ctx context.Context) (*cliproxyexecutor.StreamResult, error) {
			req, opts := codexWebsocketRequest()
			return NewCodexWebsocketsExecutor(cfg).ExecuteStream(ctx, codexTestAuth(ws.URL), req, opts)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, err := run(ctx)
			if err != nil {
				t.Fatalf("ExecuteStream() error = %v, want in-stream delivery", err)
			}
			var streamErr error
			for chunk := range result.Chunks {
				if chunk.Err != nil {
					streamErr = chunk.Err
				}
			}
			if streamErr == nil {
				t.Fatal("expected the empty response to surface as a stream error")
			}
			if allowsCredentialFailover(streamErr) {
				t.Fatal("a response that already reached the client must not move to another credential")
			}
		})
	}
}

func TestCodexExecutors_EmptyResponseAfterReasoningStartsAllowsFailover(t *testing.T) {
	frames := []string{codexCreatedEvent, codexInProgressEvent, codexEncryptedReasoningAddedEvent, codexEmptyIncompleteEvent}

	t.Run("websocket", func(t *testing.T) {
		notified, err := executeWebsocketStreamInSession(t, frames...)
		if !allowsCredentialFailover(err) {
			t.Fatalf("err = %v, want a failure another credential may retry", err)
		}
		if notified {
			t.Fatal("the downstream session must stay open for the retry")
		}
	})
	t.Run("sse", func(t *testing.T) {
		server := codexSSEServer(frames...)
		defer server.Close()
		req, opts := codexWebsocketRequest()
		_, err := NewCodexExecutor(codexBufferingConfig(true)).ExecuteStream(context.Background(), codexTestAuth(server.URL), req, opts)
		if !allowsCredentialFailover(err) {
			t.Fatalf("err = %v, want a failure another credential may retry", err)
		}
	})
}
