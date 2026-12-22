// Package config defines git-drop's per-user configuration: where it lives,
// its schema, validation and precedence rules.
package config

import (
	"fmt"
	"path/filepath"
)

const (
	appDir     = "git-drop"
	configName = "config.json"

	// EnvConfigDir and EnvStateDir override the config and state directories.
	EnvConfigDir = "GIT_DROP_CONFIG"
	EnvStateDir  = "GIT_DROP_STATE"
)

// Env looks up an environment variable, like os.LookupEnv. Injecting it keeps
// path resolution testable without touching the real environment.
type Env func(key string) (value string, ok bool)

// Paths are the resolved locations of git-drop's config and mutable state.
type Paths struct {
	ConfigDir  string // directory holding the config file
	ConfigFile string // ConfigDir/config.json
	StateDir   string // ledger, registry, lock and recovery data
}

// DefaultPaths resolves config and state locations.
//
// Order for each directory: the GIT_DROP_CONFIG / GIT_DROP_STATE override, then
// $XDG_CONFIG_HOME / $XDG_STATE_HOME (ignored when empty or relative, per the
// XDG spec), then ~/.config and ~/.local/state. An override that is set but
// empty or relative is an error because it would make state identity depend on
// the working directory.
func DefaultPaths(env Env, home string) (Paths, error) {
	configDir, err := resolveDir(env, EnvConfigDir, "XDG_CONFIG_HOME", home, ".config")
	if err != nil {
		return Paths{}, err
	}
	stateDir, err := resolveDir(env, EnvStateDir, "XDG_STATE_HOME", home, filepath.Join(".local", "state"))
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		ConfigDir:  configDir,
		ConfigFile: filepath.Join(configDir, configName),
		StateDir:   stateDir,
	}, nil
}

func resolveDir(env Env, override, xdg, home, homeSub string) (string, error) {
	if v, ok := env(override); ok {
		if v == "" {
			return "", fmt.Errorf("%s is set but empty; unset it or give an absolute path", override)
		}
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("%s must be an absolute path, got %q", override, v)
		}
		return filepath.Clean(v), nil
	}
	if v, ok := env(xdg); ok && filepath.IsAbs(v) {
		return filepath.Join(v, appDir), nil
	}
	if home == "" || !filepath.IsAbs(home) {
		return "", fmt.Errorf("cannot locate home directory (got %q); set %s to an absolute path", home, override)
	}
	return filepath.Join(home, homeSub, appDir), nil
}
