package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The catch-up timer: a systemd user timer that runs `gitdrop push --all-due`
// every hour, and once after boot or login if an hour was missed
// (Persistent=true). It is a short-lived command, not a daemon.
const (
	timerUnit   = "gitdrop-push.timer"
	serviceUnit = "gitdrop-push.service"
	unitMarker  = "# Written by gitdrop setup --global; removed by gitdrop uninstall --global."
)

// timerEnv lists the variables that decide where gitdrop keeps its files. If
// they are set when the timer is installed, the timer gets the same values,
// so it sees the same repositories.
var timerEnv = []string{"GITDROP_CONFIG", "GITDROP_STATE", "XDG_CONFIG_HOME", "XDG_STATE_HOME"}

// unitDir is where systemd reads the user's own units.
func unitDir(opts Options) string {
	if d, ok := opts.Env("XDG_CONFIG_HOME"); ok && d != "" {
		return filepath.Join(d, "systemd", "user")
	}
	return filepath.Join(opts.Home, ".config", "systemd", "user")
}

// gitdropPath is the absolute path the timer (and the pre-push hook, when
// gitdrop is not on PATH) should run: the gitdrop on PATH, else this
// executable.
func gitdropPath() string {
	if p, err := exec.LookPath("gitdrop"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
	}
	if self, err := os.Executable(); err == nil {
		return self
	}
	return "gitdrop"
}

// unitQuote quotes a value for an ExecStart= or Environment= line.
func unitQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func timerUnits(opts Options, bin string) (service, timer string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n[Unit]\nDescription=Push gitdrop commits whose time has come\n\n[Service]\nType=oneshot\n", unitMarker)
	// Never wait for a password nobody can type.
	b.WriteString("Environment=GIT_TERMINAL_PROMPT=0\n")
	// A oneshot service has no time limit, and systemd starts no new run
	// while one is active: a push hung on a dead connection would stop
	// the timer for every repository.
	b.WriteString("TimeoutStartSec=30min\n")
	for _, k := range timerEnv {
		if v, ok := opts.Env(k); ok && v != "" {
			fmt.Fprintf(&b, "Environment=%s\n", unitQuote(k+"="+v))
		}
	}
	fmt.Fprintf(&b, "ExecStart=%s push --all-due\n", unitQuote(bin))
	service = b.String()
	timer = unitMarker + "\n[Unit]\nDescription=Push due gitdrop commits every hour\n\n" +
		"[Timer]\nOnCalendar=hourly\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
	return service, timer
}

// systemctl runs `systemctl --user args...`.
func systemctl(ctx context.Context, args ...string) error {
	bin, err := exec.LookPath("systemctl")
	if err != nil {
		return err
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, append([]string{"--user"}, args...)...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}

// installTimer writes the units and enables the timer.
func installTimer(opts Options, w io.Writer) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return WithHint(UnsupportedError("the catch-up timer needs systemd, and systemctl was not found"),
			"run `gitdrop push --all-due` every hour from cron or another scheduler instead")
	}
	dir := unitDir(opts)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return StateError("cannot create "+dir, err)
	}
	service, timer := timerUnits(opts, gitdropPath())
	for name, body := range map[string]string{serviceUnit: service, timerUnit: timer} {
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && !bytes.Contains(old, []byte(unitMarker)) {
			return WithHint(SafetyError(path+" exists and gitdrop did not write it"), "remove or rename it, then run gitdrop setup --global --timer again")
		}
		tmp := path + ".gitdrop-tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			return StateError("cannot write "+path, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return StateError("cannot write "+path, err)
		}
	}
	ctx := context.Background()
	if err := systemctl(ctx, "daemon-reload"); err != nil {
		return GitError("cannot reload systemd", err)
	}
	if err := systemctl(ctx, "enable", "--now", timerUnit); err != nil {
		return WithHint(StateError("cannot enable the catch-up timer", err), "is a systemd user session running? (systemctl --user status)")
	}
	fmt.Fprintf(w, "Catch-up timer: %s runs `gitdrop push --all-due` every hour, and once after boot if an hour was missed\n", timerUnit)
	return nil
}

// removeTimer disables the timer and deletes the units gitdrop wrote.
func removeTimer(opts Options, w io.Writer) error {
	dir := unitDir(opts)
	found := false
	for _, name := range []string{timerUnit, serviceUnit} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && bytes.Contains(data, []byte(unitMarker)) {
			found = true
		}
	}
	if !found {
		fmt.Fprintln(w, "No catch-up timer installed")
		return nil
	}
	ctx := context.Background()
	if err := systemctl(ctx, "disable", "--now", timerUnit); err != nil && !errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintf(w, "gitdrop: %v (removing the files anyway)\n", err)
	}
	for _, name := range []string{timerUnit, serviceUnit} {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte(unitMarker)) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return StateError("cannot remove "+path, err)
		}
	}
	_ = systemctl(ctx, "daemon-reload")
	fmt.Fprintf(w, "Removed the catch-up timer (%s)\n", timerUnit)
	return nil
}

// timerInstalled reports whether gitdrop's timer units exist, and the
// program the service runs.
func timerInstalled(opts Options) (bool, string) {
	data, err := os.ReadFile(filepath.Join(unitDir(opts), serviceUnit))
	if err != nil || !bytes.Contains(data, []byte(unitMarker)) {
		return false, ""
	}
	if _, err := os.Stat(filepath.Join(unitDir(opts), timerUnit)); err != nil {
		return false, ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "ExecStart="); ok {
			rest = strings.TrimSuffix(rest, " push --all-due")
			return true, strings.ReplaceAll(strings.Trim(rest, `"`), "%%", "%")
		}
	}
	return true, ""
}

// timerEnabled asks systemd whether the timer is enabled; ok is false when
// systemd cannot be asked.
func timerEnabled() (enabled, ok bool) {
	bin, err := exec.LookPath("systemctl")
	if err != nil {
		return false, false
	}
	out, _ := exec.Command(bin, "--user", "is-enabled", timerUnit).Output()
	state := strings.TrimSpace(string(out))
	if state == "" {
		return false, false
	}
	return state == "enabled", true
}
