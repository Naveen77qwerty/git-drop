// Command gitdrop is the gitdrop executable.
package main

import (
	"os"

	"github.com/Naveen77qwerty/git-drop/internal/cli"
)

// version is overridden at link time: -ldflags "-X main.version=1.2.3".
var version = cli.DefaultVersion

func main() {
	os.Exit(cli.Main(cli.Options{
		In:      os.Stdin,
		Out:     os.Stdout,
		Err:     os.Stderr,
		Version: version,
	}, os.Args[1:]))
}
