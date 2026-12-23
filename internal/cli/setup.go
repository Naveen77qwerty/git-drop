package cli

import (
	"bufio"
	"context"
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
// there (so an upgraded gitdrop is used), else the binary that installed it.
func hookScript() string {
	bin := "gitdrop"
	if _, err := exec.LookPath("gitdrop"); err != nil {
		if self, err := os.Executable(); err == nil {
			bin = self
		}
	}
	return "#!/bin/sh\n" + hookMarker + " (remove with `gitdrop uninstall`)\n" +
		"exec " + shellQuote(bin) + " __pre-push \"$@\"\n"
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func newSetupCommand(opts Options) *cobra.Command {
	var noHook, global, timer, noTimer bool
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
commits leave when their time comes without you running push. --timer
installs it without asking; --no-timer does not ask.`,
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
			path, err := installHook(s.repo.HooksPath)
			if err != nil {
				return err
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

// installHook writes the managed pre-push hook into dir, refusing to replace
// a hook gitdrop did not write.
func installHook(dir string) (string, error) {
	path := filepath.Join(dir, "pre-push")
	existing, err := os.ReadFile(path)
	switch {
	case err == nil && !strings.Contains(string(existing), hookMarker):
		return "", WithHint(SafetyError(fmt.Sprintf("a pre-push hook already exists at %s and gitdrop did not write it", path)),
			"add the line `gitdrop __pre-push \"$@\" || exit 1` to it yourself, or run gitdrop setup --no-hook")
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", StateError("cannot read the existing pre-push hook", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", StateError("cannot create the hooks directory", err)
	}
	tmp := path + ".gitdrop-tmp"
	if err := os.WriteFile(tmp, []byte(hookScript()), 0o755); err != nil {
		return "", StateError("cannot write the pre-push hook", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return "", StateError("cannot make the pre-push hook executable", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", StateError("cannot install the pre-push hook", err)
	}
	return path, nil
}

func newUninstallCommand(opts Options) *cobra.Command {
	var purge, global bool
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
			path := filepath.Join(s.repo.HooksPath, "pre-push")
			if data, err := os.ReadFile(path); err == nil {
				if strings.Contains(string(data), hookMarker) {
					if err := os.Remove(path); err != nil {
						return StateError("cannot remove the pre-push hook", err)
					}
					fmt.Fprintf(w, "Removed pre-push hook %s\n", path)
				} else {
					fmt.Fprintf(w, "Left pre-push hook %s alone: gitdrop did not write it\n", path)
				}
			}
			err = s.locked(func(st *state.Store) error {
				reg, err := st.LoadRegistry()
				if err != nil {
					return err
				}
				if i := reg.Find(s.id); i >= 0 {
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
			fmt.Fprintf(w, "Unregistered %s\n", s.repo.Root)
			return nil
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also delete this repository's queue, pull requests and settings")
	cmd.Flags().BoolVar(&global, "global", false, "remove the catch-up timer")
	return cmd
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
			data, err := os.ReadFile(hook)
			switch {
			case err != nil:
				warn("no pre-push hook: plain `git push` can send commits scheduled for later (run gitdrop setup)")
			case !strings.Contains(string(data), hookMarker):
				warn("the pre-push hook at " + hook + " is not gitdrop's; make sure it runs `gitdrop __pre-push`")
			default:
				info, _ := os.Stat(hook)
				check(info != nil && info.Mode()&0o111 != 0, "pre-push hook installed", "the pre-push hook is not executable: "+hook)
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
