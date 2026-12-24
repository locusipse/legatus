// Command lgts installs Forma, Planar and Centurion and passes commands to
// them.
package main

import (
	"context"
	"os"

	"github.com/locusipse/legatus/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=<release>".
var version = "dev"

func main() {
	os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, version))
}
