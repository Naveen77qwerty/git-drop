package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	// SchemaVersion is the config schema this build reads and writes.
	SchemaVersion = 1
	// DefaultDailyLimit is the per-repository daily commit cap every
	// repository starts with.
	DefaultDailyLimit = 20
	// UTC is the only supported scheduling timezone in this release.
	UTC = "UTC"
)

// ErrUnsupportedSchema is returned for a config written by a newer git-drop.
// The file is never modified; the user must upgrade.
var ErrUnsupportedSchema = errors.New("unsupported config schema")

// Config is the global configuration file.
//
// Forward-compatibility policy: missing fields take their defaults, unknown
// fields are rejected (so a typo cannot silently fall back to a default), and a
// schema_version newer than SchemaVersion is rejected with ErrUnsupportedSchema.
type Config struct {
	SchemaVersion int `json:"schema_version"`
	// DailyLimit is the default cap applied to every repository.
	DailyLimit int    `json:"daily_limit"`
	Timezone   string `json:"timezone"`
	// Repositories holds per-repository overrides keyed by canonical absolute
	// repository root. Keeping them here leaves the repositories untouched.
	Repositories map[string]RepoConfig `json:"repositories,omitempty"`
}

// RepoConfig is one repository's overrides. A nil field inherits the global value.
type RepoConfig struct {
	DailyLimit *int `json:"daily_limit,omitempty"`
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{SchemaVersion: SchemaVersion, DailyLimit: DefaultDailyLimit, Timezone: UTC}
}

// Load reads the config file, returning defaults if it does not exist. It never
// creates or modifies the file.
func Load(p Paths) (Config, error) {
	data, err := os.ReadFile(p.ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", p.ConfigFile, err)
	}

	cfg := Default()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", p.ConfigFile, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse config %s: trailing data after the JSON object", p.ConfigFile)
	}
	if err := Validate(cfg); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", p.ConfigFile, err)
	}
	return cfg, nil
}

// Validate checks a config for supported schema, positive limits, the UTC
// timezone, and well-formed repository keys.
func Validate(c Config) error {
	switch {
	case c.SchemaVersion > SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is newer than supported version %d; upgrade git-drop",
			ErrUnsupportedSchema, c.SchemaVersion, SchemaVersion)
	case c.SchemaVersion < SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is not valid", ErrUnsupportedSchema, c.SchemaVersion)
	}
	if c.DailyLimit < 1 {
		return fmt.Errorf("daily_limit must be a positive integer, got %d", c.DailyLimit)
	}
	if c.Timezone != UTC {
		return fmt.Errorf("timezone must be %q, got %q", UTC, c.Timezone)
	}
	for repo, rc := range c.Repositories {
		if !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
			return fmt.Errorf("repository key %q must be a clean absolute path", repo)
		}
		if rc.DailyLimit != nil && *rc.DailyLimit < 1 {
			return fmt.Errorf("repository %q: daily_limit must be a positive integer, got %d", repo, *rc.DailyLimit)
		}
	}
	return nil
}

// EffectiveDailyLimit applies the precedence rule
// defaults < global config < repository config < command flag.
// repoRoot may be empty outside a repository; flag is nil when not given.
func EffectiveDailyLimit(c Config, repoRoot string, flag *int) (int, error) {
	if flag != nil {
		if *flag < 1 {
			return 0, fmt.Errorf("daily limit must be a positive integer, got %d", *flag)
		}
		return *flag, nil
	}
	if rc, ok := c.Repositories[repoRoot]; ok && rc.DailyLimit != nil {
		return *rc.DailyLimit, nil
	}
	return c.DailyLimit, nil
}
