// Package cli implements the xs command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"xs/internal/store"
	"xs/internal/switcher"
	"xs/internal/xray"
)

// version is set at build time with -ldflags "-X xs/internal/cli.version=v1.2.3".
var version = "dev"

// app holds what commands operate on.
type app struct {
	store     store.Store
	ctl       switcher.Controller
	binPath   func() (string, error) // xray binary used for probing
	out       io.Writer
	errOut    io.Writer
	verify    bool
	verifyURL string
}

// Main runs xs with args (without the program name) and returns the process
// exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	global := flag.NewFlagSet("xs", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	dir := global.String("dir", os.Getenv("XS_DIR"), "")
	bin := global.String("xray-bin", os.Getenv("XS_XRAY_BIN"), "")
	service := global.String("service", envOr("XS_SERVICE", "xray"), "")
	settle := global.Duration("settle", 5*time.Second, "")
	verifyURL := global.String("verify-url", defaultProbeURL, "")
	noVerify := global.Bool("no-verify", false, "")
	showVersion := global.Bool("version", false, "")
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usageText)
			return 0
		}
		fmt.Fprintf(stderr, "xs: %v\n\n%s", err, usageText)
		return 2
	}
	rest := global.Args()
	if *showVersion || (len(rest) > 0 && rest[0] == "version") {
		fmt.Fprintln(stdout, "xs", version)
		return 0
	}
	if len(rest) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	if *settle <= 0 {
		fmt.Fprintf(stderr, "xs: --settle must be positive\n")
		return 2
	}
	if *verifyURL != "" && !isHTTPURL(*verifyURL) {
		fmt.Fprintf(stderr, "xs: invalid --verify-url %q (expected an http:// or https:// URL)\n", *verifyURL)
		return 2
	}
	if rest[0] == "help" {
		fmt.Fprint(stdout, usageText)
		return 0
	}

	root := *dir
	if root == "" {
		def, err := defaultDir()
		if err != nil {
			fmt.Fprintf(stderr, "xs: %v\n", err)
			return 1
		}
		root = def
	}
	xr := xray.New(*service, expandHome(*bin))
	xr.SetSettle(*settle)
	a := &app{
		store:     store.Store{Dir: expandHome(root)},
		ctl:       xr,
		binPath:   xr.Bin,
		out:       stdout,
		errOut:    stderr,
		verify:    !*noVerify,
		verifyURL: *verifyURL,
	}

	err := a.Run(ctx, rest[0], rest[1:])
	var usageErr usageError
	switch {
	case err == nil, errors.Is(err, errDone):
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintf(stderr, "xs: %v\nRun 'xs help' for usage.\n", err)
		return 2
	default:
		fmt.Fprintf(stderr, "xs: %v\n", err)
		return 1
	}
}

// Run executes one command.
func (a *app) Run(ctx context.Context, command string, args []string) error {
	switch command {
	case "add":
		return a.cmdAdd(args)
	case "import":
		return a.cmdImport(args)
	case "ls", "list":
		return a.cmdList(args)
	case "use":
		return a.cmdUse(ctx, args)
	case "back":
		return a.cmdBack(args)
	case "probe":
		return a.cmdProbe(ctx, args)
	case "doctor":
		return a.cmdDoctor(args)
	case "rm", "remove":
		return a.cmdRemove(args)
	default:
		return usagef("unknown command %q", command)
	}
}

func (a *app) newSwitcher() switcher.Switcher {
	s := switcher.Switcher{Store: a.store, Ctl: a.ctl}
	if a.verify {
		s.Verify = a.verifyService
	}
	return s
}
