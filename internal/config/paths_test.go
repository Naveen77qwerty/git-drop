package config

import (
	"strings"
	"testing"
)

func envFrom(m map[string]string) Env {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestDefaultPaths(t *testing.T) {
	cases := []struct {
		name       string
		env        map[string]string
		home       string
		wantConfig string
		wantState  string
		wantFile   string
		wantErr    string
	}{
		{
			name:       "xdg values",
			env:        map[string]string{"XDG_CONFIG_HOME": "/x/cfg", "XDG_STATE_HOME": "/x/state"},
			home:       "/home/u",
			wantConfig: "/x/cfg/gitdrop", wantState: "/x/state/gitdrop",
			wantFile: "/x/cfg/gitdrop/config.json",
		},
		{
			name:       "home fallback",
			env:        map[string]string{},
			home:       "/home/u",
			wantConfig: "/home/u/.config/gitdrop", wantState: "/home/u/.local/state/gitdrop",
			wantFile: "/home/u/.config/gitdrop/config.json",
		},
		{
			name:       "empty and relative xdg are ignored",
			env:        map[string]string{"XDG_CONFIG_HOME": "", "XDG_STATE_HOME": "rel/state"},
			home:       "/home/u",
			wantConfig: "/home/u/.config/gitdrop", wantState: "/home/u/.local/state/gitdrop",
			wantFile: "/home/u/.config/gitdrop/config.json",
		},
		{
			name:       "explicit overrides win and are used as is",
			env:        map[string]string{"GITDROP_CONFIG": "/o/cfg", "GITDROP_STATE": "/o/state", "XDG_CONFIG_HOME": "/x"},
			home:       "/home/u",
			wantConfig: "/o/cfg", wantState: "/o/state",
			wantFile: "/o/cfg/config.json",
		},
		{
			name:       "overrides are cleaned",
			env:        map[string]string{"GITDROP_CONFIG": "/o/a/../cfg/", "GITDROP_STATE": "/o/state"},
			home:       "/home/u",
			wantConfig: "/o/cfg", wantState: "/o/state",
			wantFile: "/o/cfg/config.json",
		},
		{
			name:       "overrides need no home",
			env:        map[string]string{"GITDROP_CONFIG": "/o/cfg", "GITDROP_STATE": "/o/state"},
			home:       "",
			wantConfig: "/o/cfg", wantState: "/o/state",
			wantFile: "/o/cfg/config.json",
		},
		{name: "empty config override", env: map[string]string{"GITDROP_CONFIG": ""}, home: "/h", wantErr: "GITDROP_CONFIG"},
		{name: "relative config override", env: map[string]string{"GITDROP_CONFIG": "cfg"}, home: "/h", wantErr: "GITDROP_CONFIG"},
		{name: "empty state override", env: map[string]string{"GITDROP_STATE": ""}, home: "/h", wantErr: "GITDROP_STATE"},
		{name: "relative state override", env: map[string]string{"GITDROP_STATE": "./s"}, home: "/h", wantErr: "GITDROP_STATE"},
		{name: "no home and no xdg", env: map[string]string{}, home: "", wantErr: "home"},
		{name: "relative home", env: map[string]string{}, home: "home/u", wantErr: "home"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DefaultPaths(envFrom(tc.env), tc.home)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ConfigDir != tc.wantConfig || got.StateDir != tc.wantState || got.ConfigFile != tc.wantFile {
				t.Errorf("got %+v", got)
			}
		})
	}
}
