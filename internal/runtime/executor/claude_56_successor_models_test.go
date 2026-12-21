package executor

import (
	"strings"
	"testing"
)

// Claude Code 2.1.354 sends 5.6 models the same request shape as their 5.5
// predecessors, so the cloak must too.
func TestClaude56ModelsGetTheir55RequestShape(t *testing.T) {
	const tools = `"tools":[{"name":"Bash","input_schema":{"type":"object"}}]`
	for _, pair := range [][2]string{
		{"claude-opus-5-5", "claude-opus-5-6"},
		{"claude-sonnet-5-5", "claude-sonnet-5-6"},
	} {
		base, successor := pair[0], pair[1]
		t.Run(successor, func(t *testing.T) {
			for _, thinking := range []string{"", `"thinking":{"type":"adaptive"},`} {
				request := func(model string) string {
					return `{"model":"` + model + `",` + thinking + tools + `,"messages":[{"role":"user","content":"hi"}]}`
				}
				wantBetas := claudeCodeCLIBetas([]byte(request(base)), nil, true)
				gotBetas := claudeCodeCLIBetas([]byte(request(successor)), nil, true)
				if gotBetas != wantBetas {
					t.Errorf("betas with %q:\n got %s\nwant %s (as %s)", thinking, gotBetas, wantBetas, base)
				}

				wantBody := strings.ReplaceAll(string(applyClaudeCloakThinkingDisplay(applyClaudePreservedThinkingBinding([]byte(request(base))), false)), base, successor)
				gotBody := string(applyClaudeCloakThinkingDisplay(applyClaudePreservedThinkingBinding([]byte(request(successor))), false))
				if gotBody != wantBody {
					t.Errorf("body with %q:\n got %s\nwant %s", thinking, gotBody, wantBody)
				}
			}
		})
	}
	if betas := claudeCodeCLIBetas([]byte(`{"model":"claude-sonnet-5-6",`+tools+`}`), nil, true); !strings.Contains(betas, claudeMidConvToolChangesBeta) {
		t.Errorf("claude-sonnet-5-6 betas %s lack %s", betas, claudeMidConvToolChangesBeta)
	}
}
