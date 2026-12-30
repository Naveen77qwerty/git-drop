package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/config"
	"github.com/Naveen77qwerty/git-drop/internal/git"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

// hookMarker identifies a pre-push hook that gitdrop wrote and may replace or
// remove. A hook without it belongs to the user and is never touched.
const hookMarker = "# gitdrop-managed pre-push hook"

func pathsFor(opts Options) (config.Paths, error) {
	p, err := config.DefaultPaths(opts.Env, opts.Home)
	if err != nil {
		return config.Paths{}, StateError("cannot locate gitdrop's files", err)
	}
	return p, nil
}

// hookScript is the managed pre-push hook. It runs gitdrop from PATH if it is
// there (so an upgraded gitdrop is used), else the gitdrop setup found, by
// absolute path: Git runs the hook with the PATH of whatever pushes, and the
// catch-up timer's or an IDE's PATH often lacks gitdrop's directory.
func hookScript() string {
	body := "#!/bin/sh\n" + hookMarker + " (remove with `gitdrop uninstall`)\n" +
		"command -v gitdrop >/dev/null 2>&1 && exec gitdrop __pre-push \"$@\"\n" +
		"exec " + shellQuote(gitdropPath()) + " __pre-push \"$@\"\n"
	return body + hookSumPrefix + hookSum([]byte(body)) + "\n"
}

// hookSumPrefix starts the hook's last line, which holds the SHA-256 of
// everything above it, so gitdrop can tell an edited hook from its own
// without remembering anything.
const hookSumPrefix = "# gitdrop-sha256 "

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func newSetupCommand(opts Options) *cobra.Command {
	var noHook, global, timer, noTimer, forceHooks bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Set up gitdrop, register this repository and install the pre-push guard",
		Long: `Register the repository with gitdrop (gitdrop does this on first use anyway)
and install a pre-push hook that stops plain "git push" from sending commits
scheduled for later. An existing pre-push hook that gitdrop did not write is
never replaced.

--global sets up gitdrop itself (its config and state; run it anywhere) and
offers the catch-up timer: a systemd user timer that runs
"gitdrop push --all-due" every hour, and once after the machine was off, so
commits leave when their time comes without you running push (a new
branch needs one gitdrop push first). --timer installs it without asking;
--no-timer does not ask.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := cmd.OutOrStdout()
			if timer && noTimer {
				return UsageError("choose one of --timer and --no-timer")
			}
			var want *bool
			if timer || noTimer {
				want = &timer
			}
			if global {
				if noHook {
					return UsageError("--no-hook is about a repository; --global sets up gitdrop itself")
				}
				if err := globalSetup(opts, w); err != nil {
					return err
				}
				return setupTimer(opts, w, want, true)
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "Repository %s (id %s)\n", s.repo.Root, s.id)
			fmt.Fprintf(w, "Daily limit: %d (%s)\n", s.limit(), limitSource(s))
			fmt.Fprintf(w, "Time zone: %s\n", zoneLine(s.zone, s.now))
			if sys := systemZone(opts); sys != "" && sys != s.zone.String() {
				fmt.Fprintf(w, "  Your system time zone is %s; to count days there: gitdrop limit --timezone %s\n", sys, sys)
			}
			if noHook {
				fmt.Fprintln(w, "Pre-push hook: not installed (--no-hook)")
				return setupTimer(opts, w, want, false)
			}
			path, backup, err := installHook(s.repo.HooksPath, forceHooks, s.now)
			if err != nil {
				return err
			}
			if backup != "" {
				fmt.Fprintf(w, "Kept the edited hook as %s\n", backup)
			}
			if err := s.locked(func(st *state.Store) error {
				reg, err := st.LoadRegistry()
				if err != nil {
					return err
				}
				if i := reg.Find(s.id); i >= 0 {
					reg.Repositories[i].HookPath = path
				}
				return st.SaveRegistry(reg)
			}); err != nil {
				return err
			}
			fmt.Fprintf(w, "Pre-push hook: %s\n", path)
			return setupTimer(opts, w, want, false)
		},
	}
	cmd.Flags().BoolVar(&noHook, "no-hook", false, "register without installing the pre-push hook")
	cmd.Flags().BoolVar(&global, "global", false, "set up gitdrop itself (config, state, catch-up timer); works outside a repository")
	cmd.Flags().BoolVar(&timer, "timer", false, "install the hourly catch-up timer without asking")
	cmd.Flags().BoolVar(&noTimer, "no-timer", false, "do not offer the catch-up timer")
	cmd.Flags().BoolVar(&forceHooks, "force-hooks", false, "replace gitdrop's pre-push hook even if it was edited (a backup is kept)")
	return cmd
}

// globalSetup creates gitdrop's state directory and, if there is none, a
// config file with the defaults. Running it again changes nothing.
func globalSetup(opts Options, w io.Writer) error {
	paths, err := pathsFor(opts)
	if err != nil {
		return err
	}
	created := false
	var cfg config.Config
	err = state.WithLock(context.Background(), paths.StateDir, func(*state.Store) error {
		if _, err := os.Stat(paths.ConfigFile); errors.Is(err, fs.ErrNotExist) {
			created = true
			cfg = config.Default()
			return config.Save(paths, cfg)
		}
		cfg, err = config.Load(paths)
		return err
	})
	if err != nil {
		return StateError("cannot set up gitdrop's files", err)
	}
	how := "already there"
	if created {
		how = "created with the defaults"
	}
	fmt.Fprintf(w, "Config: %s (%s)\n", paths.ConfigFile, how)
	fmt.Fprintf(w, "State: %s\n", paths.StateDir)
	fmt.Fprintf(w, "Daily limit: %d (global default)\n", cfg.DailyLimit)
	fmt.Fprintf(w, "Time zone: %s\n", zoneLine(cfg.Location(), opts.now()))
	if sys := systemZone(opts); sys != "" && sys != cfg.Location().String() {
		fmt.Fprintf(w, "  Your system time zone is %s; to count days there: gitdrop limit --timezone %s\n", sys, sys)
	}
	return nil
}

// setupTimer installs the catch-up timer when want says so (or, when ask is
// set, at a terminal the user agrees), and otherwise reports whether it is
// there.
func setupTimer(opts Options, w io.Writer, want *bool, ask bool) error {
	installed, _ := timerInstalled(opts)
	switch {
	case want != nil && *want:
		return installTimer(opts, w)
	case installed:
		fmt.Fprintf(w, "Catch-up timer: installed (%s; gitdrop uninstall --global removes it)\n", timerUnit)
		return nil
	case want == nil && ask && opts.Interactive():
		fmt.Fprint(opts.Err, "Install an hourly timer that pushes due commits, also after the machine was off? [Y/n] ")
		line, _ := bufio.NewReader(opts.In).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a == "" || a == "y" || a == "yes" {
			return installTimer(opts, w)
		}
	}
	fmt.Fprintln(w, "Catch-up timer: not installed; due commits leave when you run gitdrop push (gitdrop setup --global --timer adds one)")
	return nil
}

// hookSum is the SHA-256 of a hook's content.
func hookSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hookState describes the file at a hook path.
type hookState int

const (
	hookAbsent  hookState = iota
	hookForeign           // not written by gitdrop, or a symbolic link
	hookOurs              // gitdrop's, unchanged (or written before it carried a checksum)
	hookEdited            // gitdrop's marker, but changed since gitdrop wrote it
)

// inspectHook reads the hook at path. A symbolic link is never gitdrop's:
// gitdrop writes regular files only, and must not touch the file a link
// points to.
func inspectHook(path string) (hookState, []byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return hookAbsent, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return hookForeign, nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err
	}
	text := string(data)
	if !strings.Contains(text, hookMarker) {
		return hookForeign, data, nil
	}
	i := strings.LastIndex(text, "\n"+hookSumPrefix)
	if i < 0 && oldStockHook(text) {
		return hookOurs, data, nil // written before hooks carried a checksum
	}
	if i < 0 {
		return hookEdited, data, nil
	}
	body, rest := text[:i+1], text[i+1+len(hookSumPrefix):]
	if rest != hookSum([]byte(body))+"\n" {
		return hookEdited, data, nil
	}
	return hookOurs, data, nil
}

// oldStockHook reports whether text is a hook exactly as gitdrop wrote it
// before hooks carried a checksum: one exec of "gitdrop" or of its full path.
func oldStockHook(text string) bool {
	bin, ok := strings.CutPrefix(text, "#!/bin/sh\n"+hookMarker+" (remove with `gitdrop uninstall`)\nexec ")
	if !ok {
		return false
	}
	bin, ok = strings.CutSuffix(bin, " __pre-push \"$@\"\n")
	return ok && bin != "" && !strings.Contains(bin, "\n")
}

// installHook writes the managed pre-push hook into dir, refusing to replace
// a hook gitdrop did not write, or one it wrote that has been edited since
// (unless force, which keeps the edited one as a backup). It returns the
// hook's path and the backup's path if one was made.
func installHook(dir string, force bool, now time.Time) (path, backup string, err error) {
	path = filepath.Join(dir, "pre-push")
	st, data, err := inspectHook(path)
	if err != nil {
		return "", "", StateError("cannot read the existing pre-push hook", err)
	}
	switch {
	case st == hookForeign:
		return "", "", WithHint(SafetyError(fmt.Sprintf("a pre-push hook already exists at %s and gitdrop did not write it", path)),
			"add the line `gitdrop __pre-push \"$@\" || exit 1` to it yourself, or run gitdrop setup --no-hook")
	case st == hookEdited && !force:
		return "", "", WithHint(SafetyError(fmt.Sprintf("the pre-push hook at %s was changed since gitdrop wrote it", path)),
			"gitdrop setup --force-hooks replaces it and keeps your version as a backup")
	case st == hookEdited:
		backup = path + ".gitdrop-backup-" + now.Format("20060102-150405")
		if err := os.WriteFile(backup, data, 0o644); err != nil {
			return "", "", StateError("cannot back up the edited pre-push hook", err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", StateError("cannot create the hooks directory", err)
	}
	script := []byte(hookScript())
	tmp := path + ".gitdrop-tmp"
	if err := os.WriteFile(tmp, script, 0o755); err != nil {
		return "", "", StateError("cannot write the pre-push hook", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return "", "", StateError("cannot make the pre-push hook executable", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", "", StateError("cannot install the pre-push hook", err)
	}
	return path, backup, nil
}

func newUninstallCommand(opts Options) *cobra.Command {
	var purge, global, yes, forceHooks bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the pre-push guard and unregister this repository",
		Long: `Remove gitdrop's pre-push hook (only if gitdrop wrote it) and unregister the
repository. The queue history and local pull requests are kept unless --purge
is given. Commits are never touched: scheduled commits keep their dates.

--global removes the catch-up timer instead (works anywhere); gitdrop's
config and the repositories' state are kept.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if global {
				if purge {
					return UsageError("--purge is about a repository; --global removes the catch-up timer")
				}
				return removeTimer(opts, cmd.OutOrStdout())
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if purge && !yes {
				dir := filepath.Join(s.paths.StateDir, "repos", s.id)
				if !opts.Interactive() {
					return WithHint(SafetyError("--purge deletes this repository's queue, local pull requests and settings ("+dir+")"),
						"add --yes to confirm")
				}
				fmt.Fprintf(opts.Err, "Delete this repository's queue, local pull requests and settings in %s? [y/N] ", dir)
				line, _ := bufio.NewReader(opts.In).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
					return errors.New("nothing removed")
				}
			}
			hooks := []string{filepath.Join(s.repo.HooksPath, "pre-push")}
			// Also where setup wrote the hook, if core.hooksPath has
			// changed since (Husky sets .husky): Git runs that hook again
			// once the setting goes. Only inside this repository: after a
			// move the recorded path is the old place, where another
			// repository may be now.
			err = s.locked(func(st *state.Store) error {
				reg, err := st.LoadRegistry()
				if err != nil {
					return err
				}
				if i := reg.Find(s.id); i >= 0 {
					r := reg.Repositories[i]
					if p := r.HookPath; p != "" && p != hooks[0] && (within(r.Root, p) || within(s.repo.CommonDir, p)) {
						hooks = append(hooks, p)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			// And Git's default hooks folder, where such a hook stays even
			// after an uninstall that left it there forgot the recorded path.
			if p := filepath.Join(s.repo.CommonDir, "hooks", "pre-push"); p != hooks[0] && (len(hooks) < 2 || p != hooks[1]) {
				hooks = append(hooks, p)
			}
			for _, path := range hooks {
				hs, _, err := inspectHook(path)
				if err != nil {
					return StateError("cannot read the pre-push hook", err)
				}
				switch {
				case hs == hookOurs || (hs == hookEdited && forceHooks):
					if err := os.Remove(path); err != nil {
						return StateError("cannot remove the pre-push hook", err)
					}
					fmt.Fprintf(w, "Removed pre-push hook %s\n", path)
				case hs == hookEdited:
					fmt.Fprintf(w, "Left pre-push hook %s alone: it was changed since gitdrop wrote it (--force-hooks removes it)\n", path)
				case hs == hookForeign:
					fmt.Fprintf(w, "Left pre-push hook %s alone: gitdrop did not write it\n", path)
				}
			}
			root := s.repo.Root
			err = s.locked(func(st *state.Store) error {
				reg, err := st.LoadRegistry()
				if err != nil {
					return err
				}
				if i := reg.Find(s.id); i >= 0 {
					root = reg.Repositories[i].Root // the main working tree, not a linked one
					reg.Repositories = append(reg.Repositories[:i], reg.Repositories[i+1:]...)
				}
				if err := st.SaveRegistry(reg); err != nil {
					return err
				}
				if !purge {
					return nil
				}
				if err := st.RemoveRepo(s.id); err != nil {
					return err
				}
				cfg, err := config.Load(s.paths)
				if err != nil {
					return err
				}
				if _, ok := cfg.Repositories[s.id]; ok {
					delete(cfg.Repositories, s.id)
					return config.Save(s.paths, cfg)
				}
				return nil
			})
			if err != nil {
				return err
			}
			if purge {
				if err := git.ConfigUnsetLocal(s.ctx, s.opts.Git, s.repo.Root, idKey); err != nil {
					return GitError("cannot remove gitdrop.id", err)
				}
				fmt.Fprintln(w, "Removed the queue, local pull requests and settings for this repository")
			}
			fmt.Fprintf(w, "Unregistered %s\n", root)
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also delete this repository's queue, pull requests and settings")
	cmd.Flags().BoolVar(&global, "global", false, "remove the catch-up timer")
	cmd.Flags().BoolVar(&yes, "yes", false, "with --purge: do not ask for confirmation")
	cmd.Flags().BoolVar(&forceHooks, "force-hooks", false, "remove gitdrop's pre-push hook even if it was edited")
	return cmd
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func limitSource(s *session) string {
	if rc, ok := s.cfg.Repositories[s.id]; ok && rc.DailyLimit != nil {
		return "set for this repository"
	}
	return "global default"
}

// zoneLine names a zone and, unless it is UTC, its offset at t.
func zoneLine(loc *time.Location, t time.Time) string {
	if loc == time.UTC {
		return "UTC"
	}
	return fmt.Sprintf("%s (%s now)", loc, t.In(loc).Format("-0700"))
}

// systemZone is the machine's IANA time zone name, or "" if it cannot be
// told: $TZ if it names a zone, else the target of /etc/localtime.
func systemZone(opts Options) string {
	name, _ := opts.Env("TZ")
	name = strings.TrimPrefix(name, ":")
	if name == "" {
		target, err := os.Readlink("/etc/localtime")
		if err != nil {
			return ""
		}
		_, name, _ = strings.Cut(target, "zoneinfo/")
	}
	if _, err := config.LoadZone(name); err != nil {
		return ""
	}
	return name
}

func newLimitCommand(opts Options) *cobra.Command {
	var global, unset bool
	var zone string
	cmd := &cobra.Command{
		Use:   "limit [N]",
		Short: "Show or set the daily commit limit and time zone",
		Long: `Show the daily limit, or set it. Every repository starts at the global
default (20). "gitdrop limit N" sets this repository's limit; --global N sets
the default for every repository without its own; --unset returns this
repository to the default.

Days run from 00:00 to 24:00 in one time zone, UTC unless set with
--timezone (an IANA name such as Asia/Kolkata; it applies to every
repository). Commits already made keep the day they show: a commit falls on
the date its own timestamp shows, the way GitHub's graph places it.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			var n *int
			if len(args) == 1 {
				v, err := strconv.Atoi(args[0])
				if err != nil || v < 1 {
					return UsageError(fmt.Sprintf("the limit must be a positive whole number, got %q", args[0]))
				}
				n = &v
			}
			if unset && (n != nil || global) {
				return UsageError("--unset takes no number and cannot be combined with --global")
			}
			if zone != "" {
				if n != nil || unset || global {
					return UsageError("--timezone cannot be combined with a limit, --global or --unset")
				}
				if err := setTimezone(opts, zone, w); err != nil {
					return err
				}
			}
			if global {
				return setGlobalLimit(opts, n, w)
			}
			s, err := openSession(opts)
			if err != nil {
				var e *Error
				if zone != "" && errors.As(err, &e) && e.Kind == KindUsage {
					return nil // outside a repository: the zone is set, nothing to count
				}
				return err
			}
			if n != nil || unset {
				if err := s.locked(func(*state.Store) error {
					cfg, err := config.Load(s.paths)
					if err != nil {
						return err
					}
					if cfg.Repositories == nil {
						cfg.Repositories = map[string]config.RepoConfig{}
					}
					if unset {
						delete(cfg.Repositories, s.id)
					} else {
						cfg.Repositories[s.id] = config.RepoConfig{Root: s.repo.Root, DailyLimit: n}
					}
					s.cfg = cfg
					return config.Save(s.paths, cfg)
				}); err != nil {
					return err
				}
			}
			_, q, err := s.sync()
			if err != nil {
				return err
			}
			items, err := s.usage(q)
			if err != nil {
				return err
			}
			u := schedule.DailyUsage(items, s.id, s.now, s.limit())
			fmt.Fprintf(w, "Daily limit: %d (%s)\n", s.limit(), limitSource(s))
			fmt.Fprintf(w, "Global default: %d\n", s.cfg.DailyLimit)
			fmt.Fprintf(w, "Time zone: %s\n", zoneLine(s.zone, s.now))
			fmt.Fprintf(w, "Today %s (%s): %d counted, %d left\n", u.Date.Format("2006-01-02"), s.zone, u.Count, u.Remaining)
			return nil
		},
	}
	cmd.Flags().BoolVar(&global, "global", false, "show or set the default for every repository")
	cmd.Flags().BoolVar(&unset, "unset", false, "return this repository to the global default")
	cmd.Flags().StringVar(&zone, "timezone", "", "count days in this IANA time zone (every repository), e.g. Asia/Kolkata or UTC")
	return cmd
}

// setTimezone saves the time zone days are counted in.
func setTimezone(opts Options, name string, w io.Writer) error {
	loc, err := config.LoadZone(name)
	if err != nil {
		return UsageError(err.Error())
	}
	paths, err := pathsFor(opts)
	if err != nil {
		return err
	}
	err = state.WithLock(context.Background(), paths.StateDir, func(*state.Store) error {
		cfg, err := config.Load(paths)
		if err != nil {
			return err
		}
		cfg.Timezone = loc.String()
		return config.Save(paths, cfg)
	})
	if err != nil {
		return StateError("cannot update the configuration", err)
	}
	fmt.Fprintf(w, "Days now run from 00:00 %s; commits already made keep the day they show\n", loc)
	return nil
}

func setGlobalLimit(opts Options, n *int, w interface{ Write([]byte) (int, error) }) error {
	paths, err := pathsFor(opts)
	if err != nil {
		return err
	}
	var cfg config.Config
	err = state.WithLock(context.Background(), paths.StateDir, func(*state.Store) error {
		cfg, err = config.Load(paths)
		if err != nil || n == nil {
			return err
		}
		cfg.DailyLimit = *n
		return config.Save(paths, cfg)
	})
	if err != nil {
		return StateError("cannot update the configuration", err)
	}
	fmt.Fprintf(w, "Global default: %d\n", cfg.DailyLimit)
	return nil
}

func newDoctorCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check gitdrop's setup in this repository",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			w := cmd.OutOrStdout()
			problems := 0
			check := func(ok bool, good, bad string) {
				if ok {
					fmt.Fprintf(w, "ok    %s\n", good)
				} else {
					problems++
					fmt.Fprintf(w, "FAIL  %s\n", bad)
				}
			}
			warn := func(msg string) { fmt.Fprintf(w, "warn  %s\n", msg) }

			dir, err := opts.dir()
			if err != nil {
				return err
			}
			res, err := opts.Git.Run(context.Background(), dir, "version")
			version := strings.TrimSpace(string(res.Stdout))
			check(err == nil && gitAtLeast(version, 2, 41), version, "Git 2.41 or newer is needed (found: "+version+")")
			_, lookErr := exec.LookPath("gitdrop")
			check(lookErr == nil, "gitdrop is on PATH (hooks can run it)", "gitdrop is not on PATH, so the pre-push hook may not find it")
			if installed, bin := timerInstalled(opts); installed {
				_, binErr := os.Stat(bin)
				check(binErr == nil, "catch-up timer runs "+bin, "the catch-up timer runs "+bin+", which is gone (run gitdrop setup --global --timer again)")
				if enabled, ok := timerEnabled(); ok && !enabled {
					warn("the catch-up timer is installed but not enabled: systemctl --user enable --now " + timerUnit)
				}
			} else {
				warn("no catch-up timer: due commits leave only when you run gitdrop push (gitdrop setup --global --timer)")
			}
			if v, ok := opts.Env("GITDROP_NOW"); ok && v != "" {
				warn("GITDROP_NOW is set (" + v + "): the clock is fixed, for testing only")
			}

			s, err := openSession(opts)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "ok    repository %s (id %s, limit %d a day)\n", s.repo.Root, s.id, s.limit())
			hook := filepath.Join(s.repo.HooksPath, "pre-push")
			hs, data, err := inspectHook(hook)
			switch {
			case err != nil:
				check(false, "", "cannot read the pre-push hook: "+err.Error())
			case hs == hookAbsent:
				warn("no pre-push hook: plain `git push` can send commits scheduled for later (run gitdrop setup)")
			case hs == hookForeign:
				warn("the pre-push hook at " + hook + " is not gitdrop's; make sure it runs `gitdrop __pre-push`")
			default:
				if hs == hookEdited {
					warn("the pre-push hook at " + hook + " was changed since gitdrop wrote it; check it still runs `gitdrop __pre-push`")
				}
				if hs == hookOurs && string(data) != hookScript() {
					// An older form finds gitdrop on PATH only, which the
					// timer's PATH (and an IDE's) may lack.
					warn("the pre-push hook at " + hook + " is not the one this gitdrop writes (older, or for a gitdrop elsewhere); run gitdrop setup to update it")
				}
				info, _ := os.Stat(hook)
				check(info != nil && info.Mode()&0o111 != 0, "pre-push hook installed", "the pre-push hook is not executable: "+hook+" (chmod +x it)")
			}
			if info, err := os.Stat(s.paths.StateDir); err == nil && info.Mode().Perm()&0o077 != 0 {
				warn(fmt.Sprintf("gitdrop's state directory %s can be read by other users (mode %04o): chmod 700 it", s.paths.StateDir, info.Mode().Perm()))
			}
			if res, err := s.opts.Git.Run(s.ctx, s.repo.Root, "for-each-ref", "--format=%(refname)", "refs/gitdrop/kept/"); err == nil {
				for _, ref := range strings.Fields(string(res.Stdout)) {
					warn("commits kept by `push --keep-remote` at " + ref + " (restore: git branch <name> " + ref + "; drop: git update-ref -d " + ref + ")")
				}
			}
			aliases, _ := git.ConfigMatching(s.ctx, s.opts.Git, s.repo.Root, `^alias\.`)
			root := NewRootCommand(opts)
			for key, val := range aliases {
				fields := strings.Fields(val)
				if len(fields) > 0 && !strings.HasPrefix(val, "!") && isOwn(root, fields[0]) && fields[0] != "help" {
					warn(fmt.Sprintf("`git %s` (%s) runs plain Git and skips gitdrop; use `gitdrop %s`", strings.TrimPrefix(key, "alias."), val, fields[0]))
				}
			}
			_, q, err := s.sync()
			if err != nil {
				return err
			}
			for _, e := range q.Entries {
				if e.State == state.EntryReserved {
					warn(fmt.Sprintf("reservation #%d for %s is held by process %d", e.Seq, s.fmtTime(e.ScheduledAt), e.PID))
				}
			}
			if problems > 0 {
				return ExitStatus(1)
			}
			return nil
		},
	}
}

// gitAtLeast parses "git version X.Y.Z..." and compares it to major.minor.
func gitAtLeast(version string, major, minor int) bool {
	f := strings.Fields(version)
	if len(f) < 3 {
		return false
	}
	parts := strings.SplitN(f[2], ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || (ma == major && mi >= minor)
}
