// Command gitdrop is the gitdrop executable.
package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/Naveen77qwerty/git-drop/internal/cli"
)

// version is overridden at link time: -ldflags "-X main.version=1.2.3".
var version = cli.DefaultVersion

func main() {
	os.Exit(cli.Main(cli.Options{
		In:      os.Stdin,
		Out:     os.Stdout,
		Err:     os.Stderr,
		Version: buildVersion(),
	}, os.Args[1:]))
}

// buildVersion is the link-time version, or for a build from a Git checkout
// (go build, go install) the commit it was built from, so a bug report names
// the exact build: "dev (a45f726)", or "dev (a45f726, modified)" when the
// checkout had uncommitted changes.
func buildVersion() string {
	if version != cli.DefaultVersion {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	return describeBuild(version, info.Settings)
}

func describeBuild(v string, settings []debug.BuildSetting) string {
	var rev string
	modified := false
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if rev == "" {
		return v
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if modified {
		rev += ", modified"
	}
	return fmt.Sprintf("%s (%s)", v, rev)
}
