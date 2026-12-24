package gitargs

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseCommit(t *testing.T) {
	d := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	at := 9*time.Hour + 30*time.Minute
	cases := []struct {
		name string
		in   []string
		want Commit
	}{
		{"plain message", []string{"-m", "hello"}, Commit{GitArgs: []string{"-m", "hello"}, Message: true}},
		{"message that looks like an option", []string{"-m", "--amend"}, Commit{GitArgs: []string{"-m", "--amend"}, Message: true}},
		{"cluster with value", []string{"-am", "msg"}, Commit{GitArgs: []string{"-am", "msg"}, Message: true, All: true}},
		{"attached value", []string{"-mfoo"}, Commit{GitArgs: []string{"-mfoo"}, Message: true}},
		{"gitdrop date and time", []string{"--date", "2026-12-25", "--at=09:30", "-m", "x"},
			Commit{GitArgs: []string{"-m", "x"}, Date: &d, At: &at, Message: true}},
		{"date with equals", []string{"--date=2026-12-25", "-m", "x"}, Commit{GitArgs: []string{"-m", "x"}, Date: &d, Message: true}},
		{"no-date takes back a date", []string{"--date=2026-12-25", "--no-date", "-m", "x"}, Commit{GitArgs: []string{"-m", "x"}, Message: true}},
		{"amend", []string{"--amend", "--no-edit"}, Commit{GitArgs: []string{"--amend", "--no-edit"}, Amend: true}},
		{"abbreviated amend", []string{"--amen"}, Commit{GitArgs: []string{"--amen"}, Amend: true}},
		{"amend then no-amend", []string{"--amend", "--no-amend"}, Commit{GitArgs: []string{"--amend", "--no-amend"}}},
		{"fixup", []string{"--fixup", "HEAD~1"}, Commit{GitArgs: []string{"--fixup", "HEAD~1"}, Fixup: true, Message: true}},
		{"fixup amend form", []string{"--fixup=amend:HEAD"}, Commit{GitArgs: []string{"--fixup=amend:HEAD"}, Fixup: true, Message: true}},
		{"squash", []string{"--squash=abc"}, Commit{GitArgs: []string{"--squash=abc"}, Fixup: true, Message: true}},
		{"reuse", []string{"-C", "HEAD"}, Commit{GitArgs: []string{"-C", "HEAD"}, Reuse: true, Message: true}},
		{"reedit long", []string{"--reedit-message=HEAD"}, Commit{GitArgs: []string{"--reedit-message=HEAD"}, Reuse: true, Message: true}},
		{"reset author", []string{"--reset-author"}, Commit{GitArgs: []string{"--reset-author"}, ResetAuthor: true}},
		{"dry run", []string{"--dry-run"}, Commit{GitArgs: []string{"--dry-run"}, DryRun: true}},
		{"porcelain implies dry run", []string{"--porcelain"}, Commit{GitArgs: []string{"--porcelain"}, DryRun: true}},
		// As in Git: the last of --dry-run/--no-dry-run wins, a status format
		// implies a dry run whatever --no-dry-run says, and any --no-<format>
		// clears the format.
		{"dry run then no dry run", []string{"--dry-run", "--no-dry-run"}, Commit{GitArgs: []string{"--dry-run", "--no-dry-run"}}},
		{"no dry run then short", []string{"--no-dry-run", "--short"}, Commit{GitArgs: []string{"--no-dry-run", "--short"}, DryRun: true}},
		{"short then no dry run", []string{"--short", "--no-dry-run"}, Commit{GitArgs: []string{"--short", "--no-dry-run"}, DryRun: true}},
		{"short then no short", []string{"--short", "--no-short"}, Commit{GitArgs: []string{"--short", "--no-short"}}},
		{"short then no long", []string{"--short", "--no-long"}, Commit{GitArgs: []string{"--short", "--no-long"}}},
		{"dry run then no short", []string{"--dry-run", "--no-short"}, Commit{GitArgs: []string{"--dry-run", "--no-short"}, DryRun: true}},
		{"help", []string{"-h"}, Commit{GitArgs: []string{"-h"}, Help: true}},
		{"optional gpg key stays attached", []string{"-S", "-m", "x"}, Commit{GitArgs: []string{"-S", "-m", "x"}, Message: true}},
		{"unified takes a value", []string{"-v", "-U", "5", "-m", "x"}, Commit{GitArgs: []string{"-v", "-U", "5", "-m", "x"}, Message: true}},
		{"long value separate", []string{"--author", "A <a@x>", "-m", "x"}, Commit{GitArgs: []string{"--author", "A <a@x>", "-m", "x"}, Message: true}},
		{"pathspec after dashes", []string{"-m", "x", "--", "--amend"}, Commit{GitArgs: []string{"-m", "x", "--", "--amend"}, Message: true, Selects: true}},
		{"unknown option passes", []string{"--frobnicate", "-m", "x"}, Commit{GitArgs: []string{"--frobnicate", "-m", "x"}, Message: true}},
		{"ambiguous abbreviation passes", []string{"--a"}, Commit{GitArgs: []string{"--a"}}},
		{"no-verify", []string{"-n", "--no-verify", "-m", "x"}, Commit{GitArgs: []string{"-n", "--no-verify", "-m", "x"}, Message: true}},
		{"pathspec", []string{"-m", "x", "file.txt"}, Commit{GitArgs: []string{"-m", "x", "file.txt"}, Message: true, Selects: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCommit(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseCommit(%q) =\n%+v\nwant\n%+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseCommitErrors(t *testing.T) {
	cases := map[string][]string{
		"git-style date":   {"--date", "yesterday"},
		"missing date":     {"--date"},
		"at without date":  {"--at", "09:00"},
		"bad time":         {"--date", "2026-12-25", "--at", "25:00"},
		"missing message":  {"-m"},
		"missing long arg": {"--author"},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCommit(in); err == nil {
				t.Errorf("ParseCommit(%q) succeeded", in)
			}
		})
	}
	_, err := ParseCommit([]string{"--date", "tomorrow"})
	if err == nil || !strings.Contains(err.Error(), "YYYY-MM-DD") {
		t.Errorf("error should explain the format: %v", err)
	}
}

func TestParseTimeOfDay(t *testing.T) {
	if d, err := ParseTimeOfDay("23:59:59"); err != nil || d != 23*time.Hour+59*time.Minute+59*time.Second {
		t.Errorf("got %v, %v", d, err)
	}
	if _, err := ParseTimeOfDay("9am"); err == nil {
		t.Error("9am accepted")
	}
}

func TestWhatToCommit(t *testing.T) {
	for _, tc := range []struct {
		args                     []string
		all, allowEmpty, selects bool
	}{
		{[]string{"-m", "x"}, false, false, false},
		{[]string{"-am", "x"}, true, false, false},
		{[]string{"-ma"}, false, false, false}, // "a" is -m's value
		{[]string{"--all", "-m", "x"}, true, false, false},
		{[]string{"--allow-empty", "-m", "x"}, false, true, false},
		{[]string{"-m", "x", "file.txt"}, false, false, true},
		{[]string{"-m", "x", "--", "file.txt"}, false, false, true},
		{[]string{"-p"}, false, false, true},
		{[]string{"--only", "-m", "x"}, false, false, true},
	} {
		c, err := ParseCommit(tc.args)
		if err != nil || c.All != tc.all || c.AllowEmpty != tc.allowEmpty || c.Selects != tc.selects {
			t.Errorf("%v: all=%v allowEmpty=%v selects=%v err=%v", tc.args, c.All, c.AllowEmpty, c.Selects, err)
		}
	}
}
