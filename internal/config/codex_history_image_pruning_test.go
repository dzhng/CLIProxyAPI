package config

import (
	"strings"
	"testing"
)

func TestCodexHistoryImagePruningLoadsFromUpstreamAndLegacyLayouts(t *testing.T) {
	want := CodexHistoryImagePruningConfig{MaxBytes: 2097152, StepBytes: 1048576, KeepRecent: 1}
	for name, raw := range map[string]string{
		"upstream": "upstream:\n  codex:\n    stream-bootstrap-buffering: true\n    history-image-pruning: {max-bytes: 2097152, step-bytes: 1048576, keep-recent: 1}\n",
		"legacy":   "codex:\n  history-image-pruning: {max-bytes: 2097152, step-bytes: 1048576, keep-recent: 1}\n",
	} {
		cfg, errParse := ParseConfigBytes([]byte(raw))
		if errParse != nil {
			t.Fatalf("%s: %v", name, errParse)
		}
		if cfg.Codex.HistoryImagePruning != want {
			t.Errorf("%s: history-image-pruning = %+v, want %+v", name, cfg.Codex.HistoryImagePruning, want)
		}
		migrated, _, errMigrate := NormalizeConfigLayout([]byte(raw), true)
		if errMigrate != nil {
			t.Fatalf("%s: migrate: %v", name, errMigrate)
		}
		if !strings.Contains(string(migrated), "history-image-pruning") || strings.Contains(string(migrated), "providers:") {
			t.Errorf("%s: migrated layout lost or misplaced the setting:\n%s", name, migrated)
		}
	}
}

func TestCodexHistoryImagePruningEffectiveDefaults(t *testing.T) {
	maxBytes, step, keep := CodexHistoryImagePruningConfig{MaxBytes: 2000}.Effective()
	if maxBytes != 2000 || step != 1000 || keep != 1 {
		t.Errorf("Effective() = %d, %d, %d; want 2000, 1000, 1", maxBytes, step, keep)
	}
}
