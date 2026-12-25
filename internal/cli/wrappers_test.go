package cli

import (
	"slices"
	"testing"
)

func TestLastOpt(t *testing.T) {
	cases := []struct {
		args   []string
		c      byte
		long   string
		vals   cmdOpts
		at     int
		val    string
		hasVal bool
	}{
		// Short options in clusters. A cluster ends at a letter that takes
		// a value; the rest of the cluster is that value.
		{[]string{"-sn", "HEAD"}, 'n', "no-commit", pickValues, 0, "", false}, // revert's -s is --signoff
		{[]string{"-sr"}, 'r', "rebase", pullValues, -1, "", false},           // pull's -s takes a strategy: r
		{[]string{"-xm", "1", "X"}, 'm', "mainline", pickValues, 0, "", false},
		{[]string{"-m1"}, 'm', "mainline", pickValues, 0, "1", true},
		{[]string{"-nm", "1"}, 'n', "no-commit", pickValues, 0, "", false},
		{[]string{"-mn"}, 'n', "no-commit", pickValues, -1, "", false}, // n is -m's value
		{[]string{"-Sn"}, 'n', "no-commit", pickValues, -1, "", false}, // and -S[<keyid>]'s
		{[]string{"-qr"}, 'r', "rebase", pullValues, 0, "", false},
		{[]string{"-rq"}, 'r', "rebase", pullValues, 0, "q", true},
		{[]string{"-rfalse"}, 'r', "rebase", pullValues, 0, "false", true},

		// Long options by any prefix, but not a different option.
		{[]string{"--cont"}, 0, "continue", mergeValues, 0, "", false},
		{[]string{"--continue"}, 0, "continue", mergeValues, 0, "", false},
		{[]string{"--ignore-d", "main"}, 0, "ignore-date", rebaseValues, 0, "", false},
		{[]string{"--ignore-whitespace"}, 0, "ignore-date", rebaseValues, -1, "", false},
		{[]string{"--rec"}, 'r', "rebase", pullValues, -1, "", false}, // --recurse-submodules
		{[]string{"--ff-only"}, 0, "ff", mergeValues, -1, "", false},
		{[]string{"--reb=false"}, 'r', "rebase", pullValues, 0, "false", true},
		{[]string{"--rebase="}, 'r', "rebase", pullValues, 0, "", true},

		// git revert and git cherry-pick take no abbreviation of a long
		// option (Git refuses --cont), but clusters as usual.
		{[]string{"--cont"}, 0, "continue", pickValues, -1, "", false},
		{[]string{"--continue"}, 0, "continue", pickValues, 0, "", false},
		{[]string{"--main", "1"}, 'm', "mainline", pickValues, -1, "", false},
		{[]string{"--mainline=1"}, 'm', "mainline", pickValues, 0, "1", true},
		{[]string{"-xm", "1"}, 'm', "mainline", pickValues, 0, "", false},

		// A negation is not the option.
		{[]string{"--no-reb"}, 'r', "rebase", pullValues, -1, "", false},
		{[]string{"--no-reb"}, 0, "no-rebase", pullValues, 0, "", false},
		{[]string{"--no-ignore-d"}, 0, "ignore-date", rebaseValues, -1, "", false},
		{[]string{"--commit"}, 'n', "no-commit", pickValues, -1, "", false},

		// Nothing after -- is an option.
		{[]string{"--", "--cont"}, 0, "continue", mergeValues, -1, "", false},
		{[]string{"HEAD", "--", "-n"}, 'n', "no-commit", pickValues, -1, "", false},
		{[]string{"-n", "--", "x"}, 'n', "no-commit", pickValues, 0, "", false},

		// The last use counts.
		{[]string{"-r", "--reb=false"}, 'r', "rebase", pullValues, 1, "false", true},
		{[]string{"--rebase=false", "-qr"}, 'r', "rebase", pullValues, 1, "", false},
		{[]string{"-rfalse", "-v"}, 'r', "rebase", pullValues, 0, "false", true},

		{[]string{"-"}, 'n', "no-commit", mergeValues, -1, "", false}, // merge -: the previous branch
		{nil, 'n', "no-commit", pickValues, -1, "", false},
	}
	for _, tc := range cases {
		at, val, hasVal := lastOpt(tc.args, tc.c, tc.long, tc.vals)
		if at != tc.at || val != tc.val || hasVal != tc.hasVal {
			t.Errorf("lastOpt(%q, %q, %q, %v) = %d, %q, %v; want %d, %q, %v",
				tc.args, tc.c, tc.long, tc.vals, at, val, hasVal, tc.at, tc.val, tc.hasVal)
		}
	}
}

func TestSplitRevs(t *testing.T) {
	cases := []struct {
		args  []string
		vals  cmdOpts
		flags []string
		revs  []string
	}{
		// A value-taking letter takes the rest of the cluster, or the next
		// argument when it ends the cluster.
		{[]string{"--no-edit", "-sX", "ours", "HEAD"}, pickValues, []string{"--no-edit", "-sX", "ours"}, []string{"HEAD"}}, // revert's -s is --signoff
		{[]string{"-qm", "msg"}, mergeValues, []string{"-qm", "msg"}, nil},
		{[]string{"-mmsg", "side"}, mergeValues, []string{"-mmsg"}, []string{"side"}},
		{[]string{"-s", "ours", "side"}, mergeValues, []string{"-s", "ours"}, []string{"side"}},
		{[]string{"-nm", "1", "HEAD"}, pickValues, []string{"-nm", "1"}, []string{"HEAD"}},
		{[]string{"-m1", "HEAD"}, pickValues, []string{"-m1"}, []string{"HEAD"}},
		// -S[<keyid>] and --gpg-sign[=<keyid>] never take the next argument.
		{[]string{"-S", "side"}, mergeValues, []string{"-S"}, []string{"side"}},
		{[]string{"-qS", "HEAD"}, pickValues, []string{"-qS"}, []string{"HEAD"}},
		{[]string{"--gpg-sign", "side"}, mergeValues, []string{"--gpg-sign"}, []string{"side"}},

		// A long option takes its value after = or as the next argument;
		// merge reads any prefix, revert only the full name.
		{[]string{"--message", "msg"}, mergeValues, []string{"--message", "msg"}, nil},
		{[]string{"--mess", "msg", "side"}, mergeValues, []string{"--mess", "msg"}, []string{"side"}},
		{[]string{"--strategy=ours", "side"}, mergeValues, []string{"--strategy=ours"}, []string{"side"}},
		{[]string{"--into", "x", "side"}, mergeValues, []string{"--into", "x"}, []string{"side"}},
		{[]string{"--mainline", "1", "HEAD"}, pickValues, []string{"--mainline", "1"}, []string{"HEAD"}},
		{[]string{"--main", "1", "HEAD"}, pickValues, []string{"--main"}, []string{"1", "HEAD"}},
		{[]string{"--strategy", "ort", "HEAD"}, pickValues, []string{"--strategy", "ort"}, []string{"HEAD"}},
		{[]string{"--no-edit", "HEAD"}, pickValues, []string{"--no-edit"}, []string{"HEAD"}},

		// Nothing after -- is an option.
		{[]string{"-n", "--", "-x"}, pickValues, []string{"-n"}, []string{"-x"}},
		{[]string{"-m"}, mergeValues, []string{"-m"}, nil},
	}
	for _, tc := range cases {
		flags, revs := splitRevs(tc.args, tc.vals)
		if !slices.Equal(flags, tc.flags) || !slices.Equal(revs, tc.revs) {
			t.Errorf("splitRevs(%q) = %q, %q; want %q, %q", tc.args, flags, revs, tc.flags, tc.revs)
		}
	}
}
