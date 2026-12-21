package registry

// Fork: Claude models that Anthropic and Claude Code already serve but the
// upstream catalog (embedded and router-for-me/models) does not list yet. A
// missing catalog entry means no Claude credential advertises the model, so
// requests fail with "unknown provider for model". Each entry is cloned from
// its predecessor's catalog entry and added only while the published catalog
// lacks the ID, so an upstream entry always wins and this overlay retires
// itself once upstream catches up.
var forkClaudeModelSuccessors = []struct {
	id, base, displayName string
	created               int64
}{
	// Opus 5.6 and Sonnet 5.6 shipped on 2026-12-21; Claude Code 2.1.354 uses them.
	{id: "claude-opus-5-6", base: "claude-opus-5-5", displayName: "Claude Opus 5.6", created: 1797811200},
	{id: "claude-sonnet-5-6", base: "claude-sonnet-5-5", displayName: "Claude Sonnet 5.6", created: 1797811200},
}

func withForkClaudeModels(models []*ModelInfo) []*ModelInfo {
	present := make(map[string]*ModelInfo, len(models))
	for _, model := range models {
		if model != nil {
			present[model.ID] = model
		}
	}
	for _, successor := range forkClaudeModelSuccessors {
		base := present[successor.base]
		if base == nil || present[successor.id] != nil {
			continue
		}
		model := cloneModelInfo(base)
		model.ID = successor.id
		model.DisplayName = successor.displayName
		model.Created = successor.created
		models = append(models, model)
		present[successor.id] = model
	}
	return models
}
