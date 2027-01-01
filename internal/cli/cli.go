// Package cli implements the xs command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"xs/internal/store"
	"xs/internal/switcher"
	"xs/internal/xray"
)

// version is set at build time with -ldflags "-X xs/internal/cli.version=v1.2.3".
var version = "dev"

// Exit codes.
const (
	exitOK          = 0
	exitFailure     = 1
	exitUsage       = 2
	exitInterrupted = 130
)

// app holds what commands operate on.
type app struct {
	store   store.Store
	ctl     switcher.Controller
	binPath func() (string, error) // xray binary used for probing
	in      io.Reader
	out     io.Writer
	errOut  io.Writer
}

// Main runs xs with args (without the program name) and returns the process
// exit code. Cancelling ctx interrupts the command.
func Main(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	global := flag.NewFlagSet("xs", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	dir := global.String("dir", os.Getenv("XS_DIR"), "")
	bin := global.String("xray-bin", os.Getenv("XS_XRAY_BIN"), "")
	service := global.String("service", envOr("XS_SERVICE", "xray"), "")
	showVersion := global.Bool("version", false, "")
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "xs: %v\n\n%s", err, usageText)
		return exitUsage
	}
	rest := global.Args()
	switch {
	case *showVersion || (len(rest) > 0 && rest[0] == "version"):
		fmt.Fprintln(stdout, "xs", version)
		return exitOK
	case len(rest) == 0:
		fmt.Fprint(stderr, usageText)
		return exitUsage
	case rest[0] == "help" && len(rest) == 1:
		fmt.Fprint(stdout, usageText)
		return exitOK
	case rest[0] == "help":
		rest = []string{rest[1], "-h"}
	}

	root := *dir
	if root == "" {
		def, err := defaultDir()
		if err != nil {
			fmt.Fprintf(stderr, "xs: %v\n", err)
			return exitFailure
		}
		root = def
	}
	xr := xray.New(*service, expandHome(*bin))
	a := &app{
		store:   store.Store{Dir: expandHome(root)},
		ctl:     xr,
		binPath: xr.Bin,
		in:      stdin,
		out:     stdout,
		errOut:  stderr,
	}
	return a.exitCode(a.Run(ctx, rest[0], rest[1:]))
}

// exitCode reports err to the user and returns the exit code for it.
func (a *app) exitCode(err error) int {
	var usageErr usageError
	switch {
	case err == nil, errors.Is(err, errHelpShown):
		return exitOK
	case errors.As(err, &usageErr):
		fmt.Fprintf(a.errOut, "xs: %v\n", err)
		if synopsis, ok := synopses[usageErr.command]; ok {
			fmt.Fprintf(a.errOut, "usage: xs %s\n", synopsis)
		} else {
			fmt.Fprintln(a.errOut, "run 'xs help' for the list of commands")
		}
		return exitUsage
	case errors.Is(err, context.Canceled):
		fmt.Fprintf(a.errOut, "xs: %s\n", strings.Replace(err.Error(), context.Canceled.Error(), "interrupted", 1))
		return exitInterrupted
	default:
		fmt.Fprintf(a.errOut, "xs: %v\n", err)
		return exitFailure
	}
}

// Run executes one command.
func (a *app) Run(ctx context.Context, command string, args []string) error {
	var run func(context.Context, []string) error
	switch command {
	case "add":
		run = a.cmdAdd
	case "import":
		run = a.cmdImport
	case "ls", "list":
		command, run = "ls", a.cmdList
	case "mv":
		run = a.cmdRename
	case "completion":
		run = a.cmdCompletion
	case "use":
		run = a.cmdUse
	case "back":
		run = a.cmdBack
	case "probe":
		run = a.cmdProbe
	case "doctor":
		run = a.cmdDoctor
	case "rm", "remove":
		command, run = "rm", a.cmdRemove
	default:
		return usagef("unknown command %q", command)
	}
	err := run(ctx, args)
	var usageErr usageError
	if errors.As(err, &usageErr) {
		return usageError{msg: usageErr.msg, command: command}
	}
	return err
}
