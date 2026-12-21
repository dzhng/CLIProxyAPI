package registry

import "testing"

func TestPublishedCatalogAdds56SuccessorsFromTheir55Base(t *testing.T) {
	for _, tt := range []struct{ id, base, displayName string }{
		{id: "claude-opus-5-6", base: "claude-opus-5-5", displayName: "Claude Opus 5.6"},
		{id: "claude-sonnet-5-6", base: "claude-sonnet-5-5", displayName: "Claude Sonnet 5.6"},
	} {
		t.Run(tt.id, func(t *testing.T) {
			info := LookupStaticModelInfoByChannel(tt.id, "claude")
			if info == nil {
				t.Fatalf("%s missing from the published Claude catalog", tt.id)
			}
			base := LookupStaticModelInfoByChannel(tt.base, "claude")
			if base == nil {
				t.Fatalf("%s missing from the published Claude catalog", tt.base)
			}
			if info.DisplayName != tt.displayName {
				t.Errorf("DisplayName = %q, want %q", info.DisplayName, tt.displayName)
			}
			if info.ContextLength != base.ContextLength || info.MaxCompletionTokens != base.MaxCompletionTokens {
				t.Errorf("limits = %d/%d, want %s's %d/%d", info.ContextLength, info.MaxCompletionTokens, tt.base, base.ContextLength, base.MaxCompletionTokens)
			}
			if info.Thinking == nil || base.Thinking == nil || len(info.Thinking.Levels) != len(base.Thinking.Levels) || info.Thinking.ZeroAllowed != base.Thinking.ZeroAllowed {
				t.Errorf("thinking = %+v, want %s's %+v", info.Thinking, tt.base, base.Thinking)
			}
			if variant := LookupStaticModelInfoByChannel(tt.id+"[1m]", "claude"); variant == nil || variant.ID != tt.id {
				t.Errorf("%s[1m] resolved to %+v", tt.id, variant)
			}
		})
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
	models := withForkClaudeModels([]*ModelInfo{{ID: "claude-haiku-5-5"}})
	if len(models) != 1 {
		t.Errorf("added %d models without their 5.5 bases present", len(models)-1)
	}
}
