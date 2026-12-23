// Command xs switches the outbound of an Xray configuration and restarts the
// xray systemd user service.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"xs/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// The first signal asks for an orderly end, which may include restoring the
	// previous config. A second one ends the process at once.
	context.AfterFunc(ctx, stop)
	os.Exit(cli.Main(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
