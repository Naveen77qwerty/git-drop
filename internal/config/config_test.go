package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pathsIn(t *testing.T) Paths {
	t.Helper()
	dir := t.TempDir()
	return Paths{ConfigDir: dir, ConfigFile: filepath.Join(dir, "config.json"), StateDir: filepath.Join(dir, "state")}
}

func writeConfig(t *testing.T, p Paths, body string) {
	t.Helper()
	if err := os.WriteFile(p.ConfigFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDefaults(t *testing.T) {
	d := Default()
	if d.SchemaVersion != 1 || d.DailyLimit != 20 || d.Timezone != "UTC" {
		t.Errorf("unexpected defaults: %+v", d)
	}
	if err := Validate(d); err != nil {
		t.Errorf("defaults must validate: %v", err)
	}
}

func TestLoadMissingFileReturnsDefaultsWithoutCreatingIt(t *testing.T) {
	p := pathsIn(t)
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.DailyLimit != 20 {
		t.Errorf("got %+v", got)
	}
	if _, err := os.Stat(p.ConfigFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Load must not create the config file, stat err = %v", err)
	}
}

func TestLoadFillsMissingFieldsFromDefaults(t *testing.T) {
	p := pathsIn(t)
	writeConfig(t, p, `{"schema_version": 1}`)
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.DailyLimit != 20 || got.Timezone != "UTC" {
		t.Errorf("got %+v", got)
	}
}

func TestLoadReadsValuesAndRepositoryOverrides(t *testing.T) {
	p := pathsIn(t)
	writeConfig(t, p, `{"schema_version":1,"daily_limit":5,"timezone":"UTC",
		"repositories":{"0123456789abcdef":{"root":"/work/app","daily_limit":50}}}`)
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.DailyLimit != 5 {
		t.Errorf("DailyLimit = %d", got.DailyLimit)
	}
	if lim := got.Repositories["0123456789abcdef"].DailyLimit; lim == nil || *lim != 50 {
		t.Errorf("repo override = %v", lim)
	}
}

func TestLoadRejectsBadFiles(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"malformed json", `{"daily_limit":`, "config.json"},
		{"not an object", `[1,2]`, "config.json"},
		{"trailing data", `{"schema_version":1} {}`, "trailing"},
		{"unknown field", `{"schema_version":1,"daily_limt":3}`, "daily_limt"},
		{"newer schema", `{"schema_version":2}`, "upgrade"},
		{"zero schema", `{"schema_version":0}`, "schema"},
		{"zero limit", `{"schema_version":1,"daily_limit":0}`, "daily_limit"},
		{"negative limit", `{"schema_version":1,"daily_limit":-3}`, "daily_limit"},
		{"unknown timezone", `{"schema_version":1,"timezone":"Mars/Olympus"}`, "timezone"},
		{"local timezone", `{"schema_version":1,"timezone":"Local"}`, "timezone"},
		{"empty timezone", `{"schema_version":1,"timezone":""}`, "timezone"},
		{"path as repo key", `{"schema_version":1,"repositories":{"/work/app":{"daily_limit":2}}}`, "repository id"},
		{"bad repo limit", `{"schema_version":1,"repositories":{"0123456789abcdef":{"daily_limit":0}}}`, "daily_limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := pathsIn(t)
			writeConfig(t, p, tc.body)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestNewerSchemaIsSentinelError(t *testing.T) {
	p := pathsIn(t)
	writeConfig(t, p, `{"schema_version":99}`)
	_, err := Load(p)
	if !errors.Is(err, ErrUnsupportedSchema) {
		t.Errorf("err = %v, want ErrUnsupportedSchema", err)
	}
}

func intp(n int) *int { return &n }

func TestEffectiveDailyLimitPrecedence(t *testing.T) {
	cfg := Default()
	cfg.DailyLimit = 7
	cfg.Repositories = map[string]RepoConfig{"aaaaaaaaaaaaaaaa": {DailyLimit: intp(30)}}

	cases := []struct {
		name string
		repo string
		flag *int
		want int
	}{
		{"global default for unknown repo", "bbbbbbbbbbbbbbbb", nil, 7},
		{"repo override beats global", "aaaaaaaaaaaaaaaa", nil, 30},
		{"flag beats repo override", "aaaaaaaaaaaaaaaa", intp(2), 2},
		{"flag beats global", "bbbbbbbbbbbbbbbb", intp(2), 2},
		{"no repo (outside a repository)", "", nil, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EffectiveDailyLimit(cfg, tc.repo, tc.flag)
			if err != nil || got != tc.want {
				t.Errorf("got %d, %v; want %d", got, err, tc.want)
			}
		})
	}
	if _, err := EffectiveDailyLimit(cfg, "aaaaaaaaaaaaaaaa", intp(0)); err == nil {
		t.Error("a non-positive flag value must be rejected")
	}
}

func TestEveryRepositoryStartsAtTheGlobalDefault(t *testing.T) {
	got, err := EffectiveDailyLimit(Default(), "cccccccccccccccc", nil)
	if err != nil || got != 20 {
		t.Errorf("got %d, %v; want 20", got, err)
	}
}

func TestSaveRoundTripsAndIsPrivate(t *testing.T) {
	p := pathsIn(t)
	cfg := Default()
	cfg.DailyLimit = 9
	cfg.Repositories = map[string]RepoConfig{"0123456789abcdef": {Root: "/w", DailyLimit: intp(3)}}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || got.DailyLimit != 9 || *got.Repositories["0123456789abcdef"].DailyLimit != 3 {
		t.Fatalf("Load after Save = %+v, %v", got, err)
	}
	info, err := os.Stat(p.ConfigFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config file mode = %v, %v", info, err)
	}
	cfg.DailyLimit = 0
	if err := Save(p, cfg); err == nil {
		t.Error("an invalid config must not be saved")
	}
}

func TestLoadAcceptsIANATimezones(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Kolkata", "America/New_York", "Pacific/Chatham"} {
		p := pathsIn(t)
		writeConfig(t, p, `{"schema_version":1,"timezone":"`+name+`"}`)
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := cfg.Location().String(); got != name {
			t.Errorf("Location() = %s, want %s", got, name)
		}
	}
}
