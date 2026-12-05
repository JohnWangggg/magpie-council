package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"magpie-council/internal/selector"
)

// Config holds user-level default preferences for magpie-council.
// All fields have sensible defaults so typical users never need to modify them.
type Config struct {
	Provider           string `json:"provider"`
	Mode               string `json:"mode"`
	Preset             string `json:"preset"`
	CostPreference     string `json:"cost_preference"`
	FastMaxRounds      int    `json:"fast_max_rounds"`
	DeepMaxRounds      int    `json:"deep_max_rounds"`
	HeartbeatSeconds   int    `json:"heartbeat_seconds"`
	FastTimeoutSeconds int    `json:"fast_timeout_seconds"`
	DeepTimeoutSeconds int    `json:"deep_timeout_seconds"`
	Language           string `json:"language"` // "auto", "zh", "en"
}

// Defaults returns the built-in zero-touch defaults.
func Defaults() Config {
	return Config{
		Provider:           "auto",
		Mode:               selector.ModeFast,
		Preset:             selector.PresetArchitecture,
		CostPreference:     selector.CostBalanced,
		FastMaxRounds:      3,
		DeepMaxRounds:      5,
		HeartbeatSeconds:   12,
		FastTimeoutSeconds: 60,
		DeepTimeoutSeconds: 150,
		Language:           "auto",
	}
}

// Normalize clamps and validates all fields against allowed values.
func (c Config) Normalize() Config {
	d := Defaults()
	c.Provider = strings.TrimSpace(c.Provider)
	if c.Provider == "" {
		c.Provider = d.Provider
	}
	c.Mode = selector.NormalizeMode(c.Mode)
	c.Preset = selector.NormalizePreset(c.Preset)
	c.CostPreference = selector.NormalizeCostPreference(c.CostPreference)
	if c.FastMaxRounds < 1 || c.FastMaxRounds > 8 {
		c.FastMaxRounds = d.FastMaxRounds
	}
	if c.DeepMaxRounds < 1 || c.DeepMaxRounds > 8 {
		c.DeepMaxRounds = d.DeepMaxRounds
	}
	if c.HeartbeatSeconds < 0 || c.HeartbeatSeconds > 120 {
		c.HeartbeatSeconds = d.HeartbeatSeconds
	}
	if c.FastTimeoutSeconds < 5 || c.FastTimeoutSeconds > 900 {
		c.FastTimeoutSeconds = d.FastTimeoutSeconds
	}
	if c.DeepTimeoutSeconds < 5 || c.DeepTimeoutSeconds > 900 {
		c.DeepTimeoutSeconds = d.DeepTimeoutSeconds
	}
	switch strings.ToLower(strings.TrimSpace(c.Language)) {
	case "zh", "zh-cn", "zh-hans", "chinese":
		c.Language = "zh"
	case "en", "en-us", "english":
		c.Language = "en"
	default:
		c.Language = "auto"
	}
	return c
}

// EffectiveLanguage resolves output language with precedence:
// 1. MAGPIE_COUNCIL_LANG env override (zh/en)
// 2. Explicit config.json language setting (zh/en)
// 3. System locale (LC_ALL / LANG)
// 4. Default "zh"
func (c Config) EffectiveLanguage() string {
	if envOverride := strings.ToLower(strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_LANG"))); envOverride != "" {
		if strings.HasPrefix(envOverride, "zh") {
			return "zh"
		}
		if strings.HasPrefix(envOverride, "en") {
			return "en"
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.Language)) {
	case "zh":
		return "zh"
	case "en":
		return "en"
	}
	for _, envKey := range []string{"LC_ALL", "LANG"} {
		v := strings.ToLower(strings.TrimSpace(os.Getenv(envKey)))
		if v == "" {
			continue
		}
		if strings.HasPrefix(v, "zh") {
			return "zh"
		}
		if strings.HasPrefix(v, "en") {
			return "en"
		}
	}
	return "zh"
}

// DefaultMaxRoundsFor returns the configured default round cap for fast or deep mode.
func (c Config) DefaultMaxRoundsFor(mode string) int {
	c = c.Normalize()
	if selector.NormalizeMode(mode) == selector.ModeDeep {
		return c.DeepMaxRounds
	}
	return c.FastMaxRounds
}

// DefaultPath resolves the config file path:
// 1. MAGPIE_COUNCIL_CONFIG
// 2. $XDG_CONFIG_HOME/magpie-council/config.json
// 3. ~/.config/magpie-council/config.json
func DefaultPath() (string, error) {
	if envPath := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_CONFIG")); envPath != "" {
		return filepath.Abs(envPath)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "magpie-council", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".config", "magpie-council", "config.json"), nil
}

// Load reads config from disk, transparently returning Defaults() when absent.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return Defaults(), err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Defaults(), nil
		}
		return Defaults(), fmt.Errorf("read config %s: %w", path, err)
	}
	cfg := Defaults()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Defaults(), fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg.Normalize(), nil
}

// Save atomically persists normalized Config to disk.
func Save(path string, cfg Config) (Config, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return cfg, err
		}
	}
	cfg = cfg.Normalize()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return cfg, fmt.Errorf("create config dir: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return cfg, fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".cfg-*")
	if err != nil {
		return cfg, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return cfg, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return cfg, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return cfg, err
	}
	if err := tmp.Close(); err != nil {
		return cfg, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return cfg, err
	}
	cleanup = false
	return cfg, nil
}
