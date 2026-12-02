// Package config loads config.toml, which environment variables can override
// key by key (see EnvPrefix). Secrets never live in the file and are read from
// fixed environment variables.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	EnvInviteCodes = "LEDGER_SNAP_INVITE_CODES"
	EnvOpenRouter  = "OPENROUTER_API_KEY"
	EnvTypeSafe    = "TYPESAFE_AI_API_KEY"
)

type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("无效的时长 %q: %w", text, err)
	}
	d.Duration = v
	return nil
}

type Config struct {
	Server     Server     `toml:"server"`
	Recognize  Recognize  `toml:"recognize"`
	Extraction Extraction `toml:"extraction"`
	Decision   Decision   `toml:"decision"`
	OpenRouter Endpoint   `toml:"openrouter"`
	TypeSafe   Endpoint   `toml:"typesafe"`

	// EnvOverrides lists the keys set from environment variables.
	EnvOverrides []string `toml:"-"`
}

type Server struct {
	Listen             string `toml:"listen"`
	DataDir            string `toml:"data_dir"`
	ImageRetentionDays int    `toml:"image_retention_days"`
}

type Recognize struct {
	Timezone string `toml:"timezone"`
	// ConfirmUncertain holds back drafts with low-confidence fields until the
	// user confirms them.
	ConfirmUncertain bool     `toml:"confirm_uncertain"`
	DedupWindow      Duration `toml:"dedup_window"`
	StaleScreenshot  Duration `toml:"stale_screenshot"`
	// Retries is the maximum number of retry attempts after a failed model call.
	Retries int `toml:"retries"`
}

type ExtractionModel struct {
	Model           string `toml:"model"`
	Route           string `toml:"route"`
	SchemaInPrompt  bool   `toml:"schema_in_prompt"`
	ReasoningEffort string `toml:"reasoning_effort"`
}

type ExtractionFallback struct {
	Enabled         bool   `toml:"enabled"`
	Model           string `toml:"model"`
	Route           string `toml:"route"`
	SchemaInPrompt  bool   `toml:"schema_in_prompt"`
	ReasoningEffort string `toml:"reasoning_effort"`
}

func (f ExtractionFallback) Spec() ExtractionModel {
	return ExtractionModel{
		Model:           f.Model,
		Route:           f.Route,
		SchemaInPrompt:  f.SchemaInPrompt,
		ReasoningEffort: f.ReasoningEffort,
	}
}

type Extraction struct {
	Model           string             `toml:"model"`
	Route           string             `toml:"route"`
	SchemaInPrompt  bool               `toml:"schema_in_prompt"`
	ReasoningEffort string             `toml:"reasoning_effort"`
	Fallback        ExtractionFallback `toml:"fallback"`
}

func (e Extraction) Primary() ExtractionModel {
	return ExtractionModel{
		Model:           e.Model,
		Route:           e.Route,
		SchemaInPrompt:  e.SchemaInPrompt,
		ReasoningEffort: e.ReasoningEffort,
	}
}

type Decision struct {
	Backend    string     `toml:"backend"`
	Model      string     `toml:"model"`
	Thresholds Thresholds `toml:"thresholds"`
}

type Thresholds struct {
	Category float64 `toml:"category"`
	Asset    float64 `toml:"asset"`
}

type Endpoint struct {
	BaseURL string   `toml:"base_url"`
	Timeout Duration `toml:"timeout"`
}

func Load(path string) (*Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return nil, fmt.Errorf("配置 %s 有未知字段: %v", path, keys)
	}
	if err := c.applyEnv(); err != nil {
		return nil, err
	}
	if c.Decision.Backend != "openrouter" && c.Decision.Backend != "typesafe" {
		return nil, fmt.Errorf("decision.backend 只能是 openrouter 或 typesafe")
	}
	if _, err := time.LoadLocation(c.Recognize.Timezone); err != nil {
		return nil, fmt.Errorf("recognize.timezone 无效: %w", err)
	}
	if c.Extraction.Model == "" {
		return nil, fmt.Errorf("请填写 extraction.model")
	}
	if c.Extraction.Fallback.Enabled && c.Extraction.Fallback.Model == "" {
		return nil, fmt.Errorf("启用 fallback 时请填写 extraction.fallback.model")
	}
	if c.Decision.Model == "" {
		return nil, fmt.Errorf("请填写 decision.model")
	}
	if c.Recognize.Retries < 0 {
		return nil, fmt.Errorf("recognize.retries 不能为负数")
	}
	if c.OpenRouter.Timeout.Duration <= 0 || c.TypeSafe.Timeout.Duration <= 0 {
		return nil, fmt.Errorf("接口超时时间必须大于 0")
	}
	return &c, nil
}

// Secret reads a required secret from the named environment variable.
func Secret(env string) (string, error) {
	v := strings.TrimSpace(os.Getenv(env))
	if v == "" {
		return "", fmt.Errorf("环境变量 %s 未设置", env)
	}
	return v, nil
}

func (c *Config) Location() *time.Location {
	loc, _ := time.LoadLocation(c.Recognize.Timezone)
	return loc
}
