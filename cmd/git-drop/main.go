// Command git-drop is the git-drop executable, also reachable as "git drop".
package main

import (
	"os"

	"github.com/Naveen77qwerty/git-drop/internal/cli"
)

// version is overridden at link time: -ldflags "-X main.version=1.2.3".
var version = cli.DefaultVersion

func main() {
	root := cli.NewRootCommand(cli.Options{
		In:      os.Stdin,
		Out:     os.Stdout,
		Err:     os.Stderr,
		Version: version,
	})
	os.Exit(cli.Execute(root, os.Stderr))
}
