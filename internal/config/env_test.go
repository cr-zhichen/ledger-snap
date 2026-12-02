package config

import (
	"testing"
	"time"
)

const repoConfig = "../../config.toml"

func TestEnvOverrides(t *testing.T) {
	t.Setenv("LEDGER_SNAP_DECISION_BACKEND", "typesafe")
	t.Setenv("LEDGER_SNAP_DECISION_MODEL", "jev-preview")
	t.Setenv("LEDGER_SNAP_DECISION_THRESHOLDS_CATEGORY", "0.55")
	t.Setenv("LEDGER_SNAP_EXTRACTION_SCHEMA_IN_PROMPT", "false")
	t.Setenv("LEDGER_SNAP_EXTRACTION_FALLBACK_ENABLED", "false")
	t.Setenv("LEDGER_SNAP_EXTRACTION_FALLBACK_MODEL", "openai/gpt-5-mini")
	t.Setenv("LEDGER_SNAP_RECOGNIZE_DEDUP_WINDOW", "10m")
	t.Setenv("LEDGER_SNAP_RECOGNIZE_RETRIES", "3")
	t.Setenv("LEDGER_SNAP_OPENROUTER_TIMEOUT", "60s")
	// Empty means unset; compose and invite variables are not config keys.
	t.Setenv("LEDGER_SNAP_EXTRACTION_ROUTE", "")
	t.Setenv("LEDGER_SNAP_IMAGE", "ghcr.io/cr-zhichen/ledger-snap:0.1.0")
	t.Setenv("LEDGER_SNAP_INVITE_CODES", "abc")

	c, err := Load(repoConfig)
	if err != nil {
		t.Fatal(err)
	}
	if c.Decision.Backend != "typesafe" || c.Decision.Model != "jev-preview" || c.Decision.Thresholds.Category != 0.55 ||
		c.Extraction.SchemaInPrompt || c.Extraction.Route != "cerebras" ||
		c.Extraction.Fallback.Enabled || c.Extraction.Fallback.Model != "openai/gpt-5-mini" ||
		c.Recognize.DedupWindow.Duration != 10*time.Minute || c.Recognize.Retries != 3 ||
		c.OpenRouter.Timeout.Duration != 60*time.Second {
		t.Fatalf("overrides not applied: %+v", c)
	}
	if len(c.EnvOverrides) != 9 {
		t.Fatalf("EnvOverrides = %v", c.EnvOverrides)
	}
}

func TestEnvOverrideErrors(t *testing.T) {
	for name, value := range map[string]string{
		"LEDGER_SNAP_DECISION_MODLE":         "typo",
		"LEDGER_SNAP_DECISION_PROVIDER":      "openrouter",
		"LEDGER_SNAP_EXTRACTION_PROVIDER":    "cerebras",
		"LEDGER_SNAP_RECOGNIZE_DEDUP_WINDOW": "5 minutes",
		"LEDGER_SNAP_RECOGNIZE_RETRIES":      "-1",
		"LEDGER_SNAP_DECISION_BACKEND":       "other",
		"LEDGER_SNAP_OPENROUTER_TIMEOUT":     "0s",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := Load(repoConfig); err == nil {
				t.Fatalf("%s=%s should fail", name, value)
			}
		})
	}
}

func TestDefaultConfig(t *testing.T) {
	c, err := Load(repoConfig)
	if err != nil {
		t.Fatal(err)
	}
	if c.Recognize.Retries != 2 {
		t.Fatalf("Recognize.Retries = %d, want 2", c.Recognize.Retries)
	}
	if c.Extraction.Model != "qwen/qwen3.8-27b" || c.Extraction.Route != "cerebras" || !c.Extraction.SchemaInPrompt {
		t.Fatalf("unexpected extraction defaults: %+v", c.Extraction)
	}
	if !c.Extraction.Fallback.Enabled || c.Extraction.Fallback.Model != "anthropic/claude-haiku-5.5" || c.Extraction.Fallback.SchemaInPrompt || c.Extraction.Fallback.Route != "" {
		t.Fatalf("unexpected fallback defaults: %+v", c.Extraction.Fallback)
	}
	if c.Decision.Backend != "openrouter" || c.Decision.Model != "typesafe/jev-1.14" {
		t.Fatalf("unexpected decision defaults: %+v", c.Decision)
	}
}
