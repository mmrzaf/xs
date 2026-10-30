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
	code := cli.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
