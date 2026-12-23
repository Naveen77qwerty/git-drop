package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	// The zone database is built in, so a zone name means the same thing on
	// every machine, including ones without /usr/share/zoneinfo.
	_ "time/tzdata"

	"github.com/Naveen77qwerty/git-drop/internal/state"
)

const (
	// SchemaVersion is the config schema this build reads and writes.
	SchemaVersion = 1
	// DefaultDailyLimit is the per-repository daily commit cap every
	// repository starts with.
	DefaultDailyLimit = 20
	// UTC is the default timezone: days run from 00:00 UTC.
	UTC = "UTC"
)

// ErrUnsupportedSchema is returned for a config written by a newer gitdrop.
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
	// Repositories holds per-repository overrides keyed by repository ID (the
	// `gitdrop.id` in each repository's Git config), so an override follows
	// the repository when its directory moves.
	Repositories map[string]RepoConfig `json:"repositories,omitempty"`
}

// RepoConfig is one repository's overrides. A nil field inherits the global
// value. Root is informational (the last known path), to keep the file readable.
type RepoConfig struct {
	Root       string `json:"root,omitempty"`
	DailyLimit *int   `json:"daily_limit,omitempty"`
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

// Validate checks a config for supported schema, positive limits, a known
// timezone, and well-formed repository keys.
func Validate(c Config) error {
	switch {
	case c.SchemaVersion > SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is newer than supported version %d; upgrade gitdrop",
			ErrUnsupportedSchema, c.SchemaVersion, SchemaVersion)
	case c.SchemaVersion < SchemaVersion:
		return fmt.Errorf("%w: schema_version %d is not valid", ErrUnsupportedSchema, c.SchemaVersion)
	}
	if c.DailyLimit < 1 {
		return fmt.Errorf("daily_limit must be a positive integer, got %d", c.DailyLimit)
	}
	if _, err := LoadZone(c.Timezone); err != nil {
		return err
	}
	for repo, rc := range c.Repositories {
		if !state.ValidRepoID(repo) {
			return fmt.Errorf("repository key %q is not a repository id (see `git config gitdrop.id`)", repo)
		}
		if rc.DailyLimit != nil && *rc.DailyLimit < 1 {
			return fmt.Errorf("repository %q: daily_limit must be a positive integer, got %d", repo, *rc.DailyLimit)
		}
	}
	return nil
}

// EffectiveDailyLimit applies the precedence rule
// defaults < global config < repository config < command flag.
// repoID may be empty outside a repository; flag is nil when not given.
func EffectiveDailyLimit(c Config, repoID string, flag *int) (int, error) {
	if flag != nil {
		if *flag < 1 {
			return 0, fmt.Errorf("daily limit must be a positive integer, got %d", *flag)
		}
		return *flag, nil
	}
	if rc, ok := c.Repositories[repoID]; ok && rc.DailyLimit != nil {
		return *rc.DailyLimit, nil
	}
	return c.DailyLimit, nil
}

// Save validates c and atomically replaces the config file, creating its
// directory privately if needed. The file is shared by every repository, so
// callers should hold the state lock while they load, change and save it.
func Save(p Paths, c Config) error {
	if c.SchemaVersion == 0 {
		c.SchemaVersion = SchemaVersion
	}
	if err := Validate(c); err != nil {
		return fmt.Errorf("refusing to save invalid config: %w", err)
	}
	if err := os.MkdirAll(p.ConfigDir, 0o700); err != nil {
		return fmt.Errorf("create config directory %s: %w", p.ConfigDir, err)
	}
	return state.WriteJSONAtomic(p.ConfigFile, c, 0o600)
}

// LoadZone returns the time zone with an IANA name such as "Asia/Kolkata" or
// "UTC". "Local" and the empty name are refused: a day must mean the same
// thing on every machine that reads the config.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || strings.EqualFold(name, "local") {
		return nil, fmt.Errorf("timezone must be an IANA name like \"Asia/Kolkata\" or \"UTC\", got %q", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("timezone %q is not a known IANA time zone (like \"Asia/Kolkata\" or \"UTC\")", name)
	}
	return loc, nil
}

// Location is the configured time zone (UTC if the config was not validated).
func (c Config) Location() *time.Location {
	loc, err := LoadZone(c.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}
