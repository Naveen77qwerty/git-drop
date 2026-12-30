package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"

	"github.com/Naveen77qwerty/git-drop/internal/queue"
	"github.com/Naveen77qwerty/git-drop/internal/schedule"
	"github.com/Naveen77qwerty/git-drop/internal/state"
	"github.com/spf13/cobra"
)

func newQueueCommand(opts Options) *cobra.Command {
	var asJSON, all, explain bool
	cmd := &cobra.Command{
		Use:   "queue [--explain [DATE]]",
		Short: "Show each branch's queue of local commits and today's count",
		Long: `Show the first-in, first-out queue of every branch: the local commits not yet
on the remote, oldest first, with the time each may leave.

  ready    gitdrop push sends it now
  waiting  scheduled for later
  blocked  due, but behind a waiting commit: a branch drains in order, along
           its own first-parent history, so a due commit from a merged
           branch waits for its merge commit

--json prints the same as JSON (for editors and scripts). --explain shows how
a day (today, or DATE as YYYY-MM-DD) was counted: every commit on it, and why
it counts or not.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && !explain {
				return UsageError("a DATE goes with --explain")
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			if explain {
				return explainDay(s, cmd.OutOrStdout(), args)
			}
			snap, q, err := s.sync()
			if err != nil {
				return err
			}
			items, err := s.usage(q)
			if err != nil {
				return err
			}
			today := schedule.DailyUsage(items, s.id, s.now, s.limit())
			view := buildQueueView(s, snap, q, today, all)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(view)
			}
			printQueue(cmd.OutOrStdout(), view, s.zone)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&all, "all", false, "also list branches with nothing outgoing")
	cmd.Flags().BoolVar(&explain, "explain", false, "show how a day was counted, commit by commit")
	return cmd
}

type queueView struct {
	Repository   string      `json:"repository"`
	ID           string      `json:"id"`
	Now          time.Time   `json:"now"`
	Timezone     string      `json:"timezone"` // the zone "today" is in
	Today        usageView   `json:"today"`
	Lanes        []laneView  `json:"lanes"`
	Reservations []entryView `json:"reservations"`
}

type usageView struct {
	Date      string `json:"date"`
	Count     int    `json:"count"`
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
}

type laneView struct {
	Branch    string       `json:"branch"`
	Remote    string       `json:"remote,omitempty"`
	RemoteRef string       `json:"remote_ref,omitempty"`
	Upstream  string       `json:"upstream,omitempty"`
	Gone      bool         `json:"gone,omitempty"`
	Ready     int          `json:"ready"`
	NextAt    *time.Time   `json:"next_at,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
	Commits   []commitView `json:"commits"`
}

type commitView struct {
	Seq           int64     `json:"seq,omitempty"`
	ID            string    `json:"id"`
	Parents       []string  `json:"parents"`
	Subject       string    `json:"subject"`
	Author        string    `json:"author"`
	AuthorDate    time.Time `json:"author_date"`
	CommitterDate time.Time `json:"committer_date"`
	ScheduledAt   time.Time `json:"scheduled_at"`
	Status        string    `json:"status"`
	Kind          string    `json:"kind,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	Forced        bool      `json:"forced,omitempty"`
	PR            int       `json:"pr,omitempty"`
}

type entryView struct {
	Seq         int64     `json:"seq"`
	Kind        string    `json:"kind"`
	ScheduledAt time.Time `json:"scheduled_at"`
	PID         int       `json:"pid"`
}

func buildQueueView(s *session, snap queue.Snapshot, q state.Queue, today schedule.Usage, all bool) queueView {
	v := queueView{
		Repository: s.repo.Root, ID: s.id, Now: s.now, Timezone: s.zone.String(),
		Today: usageView{Date: today.Date.Format("2006-01-02"), Count: today.Count, Limit: today.Limit, Remaining: today.Remaining},
		Lanes: []laneView{}, Reservations: []entryView{},
	}
	for _, l := range snap.Lanes {
		if len(l.Commits) == 0 && !all {
			continue
		}
		lv := laneView{Branch: l.Branch.Name, Remote: l.Remote, RemoteRef: l.RemoteRef, Gone: l.Gone, Truncated: l.Truncated, Commits: []commitView{}}
		if l.Branch.TrackingRef != "" {
			lv.Upstream = l.Branch.TrackingRef
		}
		_, lv.Ready = l.PushTarget()
		if t := l.NextAt(); !t.IsZero() {
			lv.NextAt = &t
		}
		for _, c := range l.Commits {
			lv.Commits = append(lv.Commits, commitView{
				Seq: c.Seq, ID: c.ID, Parents: nonNil(c.Parents), Subject: c.Subject, Author: c.Author.Email,
				AuthorDate: c.AuthorDate.UTC(), CommitterDate: c.CommitterDate.UTC(), ScheduledAt: c.Latest().UTC(),
				Status: status(c), Kind: string(c.Kind), Reason: c.Reason, Forced: c.Forced, PR: c.PR,
			})
		}
		v.Lanes = append(v.Lanes, lv)
	}
	for _, e := range q.Entries {
		if e.State == state.EntryReserved {
			v.Reservations = append(v.Reservations, entryView{Seq: e.Seq, Kind: string(e.Kind), ScheduledAt: e.ScheduledAt, PID: e.PID})
		}
	}
	return v
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func status(c queue.LaneCommit) string {
	switch {
	case c.Ready:
		return "ready"
	case c.Due:
		return "blocked"
	default:
		return "waiting"
	}
}

func printQueue(w io.Writer, v queueView, loc *time.Location) {
	fmt.Fprintf(w, "Today %s (%s): %d of %d counted, %d left\n", v.Today.Date, loc, v.Today.Count, v.Today.Limit, v.Today.Remaining)
	if len(v.Lanes) == 0 {
		fmt.Fprintln(w, "\nNothing outgoing: every branch is on its remote.")
	}
	for _, l := range v.Lanes {
		target := "no remote"
		switch {
		case l.Gone:
			target = l.Remote + "/" + trimHeads(l.RemoteRef) + " (gone)"
		case l.Upstream != "":
			target = l.Remote + "/" + trimHeads(l.RemoteRef)
		case l.Remote != "":
			target = l.Remote + "/" + trimHeads(l.RemoteRef) + " (new)"
		}
		fmt.Fprintf(w, "\n%s -> %s: %s, %d ready to push\n", l.Branch, target, plural(len(l.Commits), "commit", "commits"), l.Ready)
		if l.Truncated {
			fmt.Fprintln(w, "  (older commits not shown)")
		}
		for _, c := range l.Commits {
			seq := "  -"
			if c.Seq > 0 {
				seq = "#" + strconv.FormatInt(c.Seq, 10)
			}
			kind := c.Kind
			if kind == "" {
				kind = "-"
			}
			fmt.Fprintf(w, "  %-5s %s  %-23s %-8s %-11s %s\n", seq, short(c.ID), fmtTime(c.ScheduledAt, loc), c.Status, kind, c.Subject)
		}
	}
	for _, r := range v.Reservations {
		fmt.Fprintf(w, "\nReserved: #%d for %s (process %d)\n", r.Seq, fmtTime(r.ScheduledAt, loc), r.PID)
	}
}

func trimHeads(ref string) string {
	const p = "refs/heads/"
	if len(ref) > len(p) && ref[:len(p)] == p {
		return ref[len(p):]
	}
	return ref
}

func newPlanCommand(opts Options) *cobra.Command {
	return &cobra.Command{
		Use:   "plan [N]",
		Short: "Show where the next N commits on this branch would be scheduled",
		Long: `Show the times the next N commits (default 5) made with gitdrop commit on the
current branch would get, without changing anything.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			n := 5
			if len(args) == 1 {
				v, err := strconv.Atoi(args[0])
				if err != nil || v < 1 || v > 1000 {
					return UsageError(fmt.Sprintf("N must be a number from 1 to 1000, got %q", args[0]))
				}
				n = v
			}
			s, err := openSession(opts)
			if err != nil {
				return err
			}
			_, q, err := s.sync()
			if err != nil {
				return err
			}
			items, err := s.usage(q)
			if err != nil {
				return err
			}
			floor := s.floorAfter("HEAD")
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Next %s on %s (limit %d a day, %s):\n", plural(n, "commit", "commits"), s.repo.Branch, s.limit(), s.zone)
			for i := 1; i <= n; i++ {
				req := schedule.CommitRequest{RepositoryID: s.id, Now: s.now, NotBefore: floor}
				a, err := schedule.Allocate(req, items, s.policy())
				if err != nil {
					return scheduleError(err)
				}
				fmt.Fprintf(w, "  %2d. %-23s %s\n", i, s.fmtTime(a.ScheduledAt), s.describe(a, scheduled{req: req}, state.Entry{}, ""))
				items = append(items, schedule.LedgerItem{RepositoryID: s.id, ScheduledAt: a.ScheduledAt, Status: schedule.StatusReserved})
				floor = a.ScheduledAt.Add(time.Second)
			}
			return nil
		},
	}
}

// explainDay prints every commit and reservation that falls on one day, with
// the verdict the count gave it.
func explainDay(s *session, w io.Writer, args []string) error {
	day := s.now
	if len(args) == 1 {
		d, err := time.ParseInLocation("2006-01-02", args[0], s.zone)
		if err != nil {
			return UsageError(fmt.Sprintf("not a date (YYYY-MM-DD): %q", args[0]))
		}
		day = d
	}
	_, q, err := s.sync()
	if err != nil {
		return err
	}
	email, err := s.email()
	if err != nil {
		return err
	}
	census, err := queue.Census(s.ctx, s.queueRepo(), q, email, s.now, s.repo.HeadID != "")
	if err != nil {
		return GitError("cannot count the commits", err)
	}
	var items []schedule.LedgerItem
	var lines []queue.Seen
	y, m, d := day.Date()
	for _, c := range census {
		if c.Item != nil {
			items = append(items, *c.Item)
		}
		if cy, cm, cd := c.At.Date(); cy == y && cm == m && cd == d {
			lines = append(lines, c)
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.Before(lines[j].At) })
	u := schedule.DailyUsage(items, s.id, day, s.limit())
	fmt.Fprintf(w, "%s (%s): %d of %d counted, %d left\n", day.Format("2006-01-02"), s.zone, u.Count, u.Limit, u.Remaining)
	if len(lines) == 0 {
		fmt.Fprintln(w, "  no commits on this day")
	}
	if yesterday := s.now.AddDate(0, 0, -1); time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Before(time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 0, 0, 0, 0, time.UTC)) {
		fmt.Fprintln(w, "  (only yesterday and later are counted: earlier days cannot take new commits)")
	}
	for _, c := range lines {
		id := "-      "
		if c.ID != "" {
			id = short(c.ID)
		}
		fmt.Fprintf(w, "  %s  %s  %-16s  %s  (%s)\n", id, c.At.Format("2006-01-02 15:04:05 -0700"), c.Email, c.Subject, c.Verdict)
	}
	fmt.Fprintln(w, "A commit falls on the date its own timestamp shows; only commits by "+email+" count.")
	return nil
}
