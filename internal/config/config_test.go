package config

import (
	"path/filepath"
	"testing"
)

func TestLoadSaveDefaultsAndNormalization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")

	// Missing file returns clean defaults.
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file error: %v", err)
	}
	if cfg.Provider != "auto" || cfg.Mode != "fast" || cfg.Preset != "architecture" || cfg.FastMaxRounds != 3 || cfg.DeepMaxRounds != 5 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Out-of-range fields get normalized on Save.
	saved, err := Save(path, Config{
		Provider:         "workbuddy",
		Mode:             "DEEP",
		Preset:           "review",
		CostPreference:   "sub",
		FastMaxRounds:    99,
		DeepMaxRounds:    4,
		HeartbeatSeconds: 15,
		Language:         "en-US",
	})
	if err != nil {
		t.Fatalf("Save error: %v", err)
	}
	if saved.Mode != "deep" || saved.Preset != "code_review" || saved.CostPreference != "subscription_first" || saved.FastMaxRounds != 3 || saved.DeepMaxRounds != 4 || saved.Language != "en" {
		t.Fatalf("unexpected normalized config: %+v", saved)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload error: %v", err)
	}
	if reloaded != saved {
		t.Fatalf("reloaded=%+v != saved=%+v", reloaded, saved)
	}

	// MAGPIE_COUNCIL_LANG env override must take precedence over saved config.json language.
	t.Setenv("MAGPIE_COUNCIL_LANG", "zh")
	if got := reloaded.EffectiveLanguage(); got != "zh" {
		t.Fatalf("EffectiveLanguage with MAGPIE_COUNCIL_LANG=zh = %q, want zh", got)
	}
}
