package registry

import "testing"

func TestForkClaudeModelsCloneTheirBase(t *testing.T) {
	bases := []*ModelInfo{
		{ID: "claude-opus-5-5", ContextLength: 1, Thinking: &ThinkingSupport{Levels: []string{"low", "max"}}},
		{ID: "claude-sonnet-5-5", ContextLength: 2},
	}
	byID := make(map[string]*ModelInfo)
	for _, model := range withForkClaudeModels(bases) {
		byID[model.ID] = model
	}
	opus, sonnet := byID["claude-opus-5-6"], byID["claude-sonnet-5-6"]
	if opus == nil || sonnet == nil {
		t.Fatalf("overlay did not add both 5.6 models: %v", byID)
	}
	if opus.DisplayName != "Claude Opus 5.6" || opus.ContextLength != 1 || opus.Thinking == nil || len(opus.Thinking.Levels) != 2 {
		t.Errorf("opus = %+v, want a renamed copy of its base", opus)
	}
	if sonnet.DisplayName != "Claude Sonnet 5.6" || sonnet.ContextLength != 2 {
		t.Errorf("sonnet = %+v, want a renamed copy of its base", sonnet)
	}
	if bases[0].ID != "claude-opus-5-5" {
		t.Errorf("overlay changed the base entry: %+v", bases[0])
	}
}

func TestPublishedCatalogServes56Models(t *testing.T) {
	for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		for _, name := range []string{id, id + "[1m]"} {
			if info := LookupStaticModelInfoByChannel(name, "claude"); info == nil || info.ID != id {
				t.Errorf("%s resolved to %+v", name, info)
			}
		}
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
