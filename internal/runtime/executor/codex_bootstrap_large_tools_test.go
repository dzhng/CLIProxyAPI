package executor

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// codexServerErrorEvent is the retryable rejection upstream sent on 2026-12-21 after the
// handshake of gpt-6.2-sol turns from an agent client with ~450 MCP tools.
const codexServerErrorEvent = `{"type":"error","error":{"type":"server_error","code":null,"message":"An error occurred while processing your request. You can retry your request, or contact us through our help center if the error persists.","param":null},"sequence_number":2}`

// codexLargeToolHandshake returns response.created and response.in_progress frames that echo a tool
// list of roughly toolBytes, the way upstream echoes the request's tools in the response object.
func codexLargeToolHandshake(toolBytes int) (created, inProgress string) {
	var tools strings.Builder
	tools.WriteString("[")
	description := strings.Repeat("d", 2000)
	for i := 0; tools.Len() < toolBytes; i++ {
		if i > 0 {
			tools.WriteString(",")
		}
		fmt.Fprintf(&tools, `{"type":"function","name":"mcp__tool_%d","description":"%s","parameters":{"type":"object","properties":{}}}`, i, description)
	}
	tools.WriteString("]")
	created = `{"type":"response.created","response":{"id":"resp_1","model":"gpt-5.6-terra","status":"in_progress","tools":` + tools.String() + `}}`
	inProgress = `{"type":"response.in_progress","response":{"id":"resp_1","model":"gpt-5.6-terra","status":"in_progress","tools":` + tools.String() + `}}`
	return created, inProgress
}

// A ~1 MiB tool list echoed by both handshake frames must not exhaust the bootstrap byte budget:
// a retryable rejection after the handshake still fails the attempt so the conductor can retry it
// on another credential, instead of reaching the client inside a 200 stream.
func TestCodexWebsocketsExecutor_BootstrapBuffering_LargeToolEchoStillFailsOver(t *testing.T) {
	created, inProgress := codexLargeToolHandshake(1100 << 10)
	for name, rejection := range map[string]string{"server_error": codexServerErrorEvent, "overload": codexOverloadEvent} {
		t.Run(name, func(t *testing.T) {
			server := codexWebsocketServer(t, created, inProgress, rejection)
			defer server.Close()

			req, opts := codexWebsocketRequest()
			result, err := NewCodexWebsocketsExecutor(codexBufferingConfig(true)).ExecuteStream(context.Background(), codexTestAuth(server.URL), req, opts)
			if err == nil {
				if result != nil {
					drainChunks(result)
				}
				t.Fatal("expected ExecuteStream to fail the attempt so the conductor can fail over")
			}
			if result != nil {
				t.Fatal("expected nil result so the buffered handshake cannot reach the client")
			}
		})
	}
}

func TestCodexExecutor_BootstrapBuffering_LargeToolEchoStillFailsOver(t *testing.T) {
	created, inProgress := codexLargeToolHandshake(1100 << 10)
	for name, rejection := range map[string]string{"server_error": codexServerErrorEvent, "overload": codexOverloadEvent} {
		t.Run(name, func(t *testing.T) {
			server := codexSSEServer(created, inProgress, rejection)
			defer server.Close()

			req, opts := codexTestRequest()
			result, err := NewCodexExecutor(codexBufferingConfig(true)).ExecuteStream(context.Background(), codexTestAuth(server.URL), req, opts)
			if err == nil {
				if result != nil {
					drainChunks(result)
				}
				t.Fatal("expected ExecuteStream to fail the attempt so the conductor can fail over")
			}
			if result != nil {
				t.Fatal("expected nil result so the buffered handshake cannot reach the client")
			}
		})
	}
}
