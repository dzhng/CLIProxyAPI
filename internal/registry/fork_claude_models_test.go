package registry

import "testing"

func TestPublishedCatalogAddsOpus56FromOpus55(t *testing.T) {
	info := LookupStaticModelInfoByChannel("claude-opus-5-6", "claude")
	if info == nil {
		t.Fatal("claude-opus-5-6 missing from the published Claude catalog")
	}
	base := LookupStaticModelInfoByChannel("claude-opus-5-5", "claude")
	if base == nil {
		t.Fatal("claude-opus-5-5 missing from the published Claude catalog")
	}
	if info.DisplayName != "Claude Opus 5.6" {
		t.Errorf("DisplayName = %q", info.DisplayName)
	}
	if info.ContextLength != base.ContextLength || info.MaxCompletionTokens != base.MaxCompletionTokens {
		t.Errorf("limits = %d/%d, want Opus 5.5's %d/%d", info.ContextLength, info.MaxCompletionTokens, base.ContextLength, base.MaxCompletionTokens)
	}
	if info.Thinking == nil || base.Thinking == nil || len(info.Thinking.Levels) != len(base.Thinking.Levels) || info.Thinking.ZeroAllowed != base.Thinking.ZeroAllowed {
		t.Errorf("thinking = %+v, want Opus 5.5's %+v", info.Thinking, base.Thinking)
	}
	if variant := LookupStaticModelInfoByChannel("claude-opus-5-6[1m]", "claude"); variant == nil || variant.ID != "claude-opus-5-6" {
		t.Errorf("claude-opus-5-6[1m] resolved to %+v", variant)
	}
}

func TestForkClaudeModelsDeferToUpstreamEntry(t *testing.T) {
	upstream := &ModelInfo{ID: "claude-opus-5-6", DisplayName: "upstream", ContextLength: 2}
	models := withForkClaudeModels([]*ModelInfo{{ID: "claude-opus-5-5", ContextLength: 1}, upstream})
	count := 0
	for _, model := range models {
		if model.ID == "claude-opus-5-6" {
			count++
			if model != upstream {
				t.Errorf("overlay replaced the upstream entry: %+v", model)
			}
		}
	}
	if count != 1 {
		t.Errorf("claude-opus-5-6 entries = %d, want 1", count)
	}
}

func TestForkClaudeModelsNeedTheirBase(t *testing.T) {
	models := withForkClaudeModels([]*ModelInfo{{ID: "claude-sonnet-5-5"}})
	if len(models) != 1 {
		t.Errorf("added %d models without claude-opus-5-5 present", len(models)-1)
	}
}
