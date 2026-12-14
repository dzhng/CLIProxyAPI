package openai

import (
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// historyPayload builds a Codex request whose inline images A-D (1000 base64
// bytes each) sit in message content and in tool outputs, with an external
// image URL between them and optional trailing text.
func historyPayload(trailing string) []byte {
	img := func(tag string) string { return "data:image/png;base64," + strings.Repeat(tag, 1000) }
	input := `{"type":"message","role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"` + img("A") + `"}]},` +
		`{"type":"function_call_output","call_id":"c1","output":[{"type":"input_image","image_url":"` + img("B") + `"}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"https://example.com/x.png"}]},` +
		`{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_image","image_url":{"url":"` + img("C") + `"}}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_image","image_url":"` + img("D") + `"},{"type":"input_text","text":"now"}]}`
	if trailing != "" {
		input += `,{"type":"message","role":"user","content":[{"type":"input_text","text":"` + trailing + `"}]}`
	}
	return []byte(`{"model":"gpt-5","input":[` + input + `],"stream":true}`)
}

func remainingImages(payload []byte) string {
	var kept strings.Builder
	for _, tag := range []string{"A", "B", "C", "D"} {
		if strings.Contains(string(payload), strings.Repeat(tag, 1000)) {
			kept.WriteString(tag)
		}
	}
	return kept.String()
}

func TestPruneCodexHistoryImagesRemovesOldestUntilUnderLimit(t *testing.T) {
	payload := historyPayload("")
	settings := config.CodexHistoryImagePruningConfig{MaxBytes: len(payload) - 1500, StepBytes: 500}
	got := pruneCodexHistoryImages(nil, settings, payload)

	if !ojson.ValidBytes(got) {
		t.Fatalf("pruned payload is not valid JSON")
	}
	if len(got) > settings.MaxBytes {
		t.Errorf("pruned size %d, want at most %d", len(got), settings.MaxBytes)
	}
	if kept := remainingImages(got); kept != "CD" {
		t.Errorf("kept images %q, want the newest CD", kept)
	}
	for _, untouched := range []string{"https://example.com/x.png", `"text":"look"`, `"text":"now"`, `"call_id":"c1"`} {
		if !strings.Contains(string(got), untouched) {
			t.Errorf("%s was removed", untouched)
		}
	}
	if note := ojson.GetBytes(got, "input.1.output.0.text").String(); !strings.Contains(note, "removed by the proxy") {
		t.Errorf("tool-output image replaced with %q, want the omission note", note)
	}
	if ojson.GetBytes(got, "input.#").Int() != 5 || !ojson.GetBytes(got, "stream").Bool() {
		t.Errorf("request structure changed")
	}
}

func TestPruneCodexHistoryImagesCutMovesOnlyPerStep(t *testing.T) {
	base := historyPayload("")
	settings := config.CodexHistoryImagePruningConfig{MaxBytes: len(base) - 100, StepBytes: 900}

	first := remainingImages(pruneCodexHistoryImages(nil, settings, base))
	// The next turn adds less than a step, so the same images stay removed and the prefix is unchanged.
	grown := remainingImages(pruneCodexHistoryImages(nil, settings, historyPayload(strings.Repeat("x", 600))))
	if first != "BCD" || grown != first {
		t.Fatalf("kept images %q then %q, want BCD both times", first, grown)
	}
	// Growth past the step moves the cut by a whole step.
	if moved := remainingImages(pruneCodexHistoryImages(nil, settings, historyPayload(strings.Repeat("x", 2500)))); moved != "D" {
		t.Errorf("kept images after growing past the step %q, want D", moved)
	}
}

func TestPruneCodexHistoryImagesLeavesRequestAlone(t *testing.T) {
	payload := historyPayload("")
	for name, settings := range map[string]config.CodexHistoryImagePruningConfig{
		"disabled":       {},
		"under the size": {MaxBytes: len(payload)},
		"only newest":    {MaxBytes: 1, KeepRecent: 4},
	} {
		if got := pruneCodexHistoryImages(nil, settings, payload); string(got) != string(payload) {
			t.Errorf("%s: payload changed", name)
		}
	}
	textOnly := []byte(`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + strings.Repeat("y", 5000) + `"}]}]}`)
	if got := pruneCodexHistoryImages(nil, config.CodexHistoryImagePruningConfig{MaxBytes: 100}, textOnly); string(got) != string(textOnly) {
		t.Errorf("text-only request over the limit was changed")
	}
}
