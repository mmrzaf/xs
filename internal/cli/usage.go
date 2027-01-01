package cli

import (
	"errors"
	"fmt"
)

const usageText = `xs switches the outbound of an Xray config and restarts the xray user service.

usage: xs [options] <command> [arguments]

Commands:
  add [name] <link|file|->  add an outbound from a vless:// link or a JSON file;
                            - reads either from standard input
  import <config>...        import outbounds from complete Xray configs; creates
                            base.json from the first one when it is missing
  ls                        list outbounds; * marks the active one
  use <name>                switch to an outbound and restart xray
  use --fastest [name...]   probe outbounds and switch when one is clearly faster
  back                      return to the previous config
  probe [name...]           test outbounds; --stability adds throughput and jitter
  doctor                    check the installation and configuration
  mv <name> <new name>      rename an outbound
  rm <name>...              remove outbounds
  completion                print a bash completion script
  version                   print the version

Names may be abbreviated to any unique part, in any case; rm wants them in full.

use and back return as soon as the service restarts. With --check they wait for
it to stay up and fetch a URL through it, and roll back when either fails.

Options:
  --dir DIR         config directory (env XS_DIR, default <user config dir>/xray)
  --xray-bin PATH   xray binary (env XS_XRAY_BIN, default: xray on PATH,
                    then ~/.local/bin/xray)
  --service NAME    systemd user unit (env XS_SERVICE, default xray)

Run 'xs help <command>' for the options of a command.
`

// synopses holds the usage line of every command.
var synopses = map[string]string{
	"add":    "add [--force] [name] <vless-link|file|->",
	"import": "import [--force] <config.json>...",
	"ls":     "ls [--names]",
	"mv":     "mv <name> <new name>",
	"use": "use [--check] <name>\n" +
		"       xs use --fastest [--check] [--stability] [probe options] [name...]",
	"back":       "back [--check]",
	"probe":      "probe [--stability] [--json] [probe options] [name...]",
	"doctor":     "doctor",
	"completion": "completion",
	"rm":         "rm [--force] <name>...",
}

// usageError marks an error caused by wrong command-line usage.
type usageError struct {
	msg     string
	command string // the command that was attempted, empty when there is none
}

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{msg: fmt.Sprintf(format, args...)}
}

// errHelpShown means the user asked for a command's help and got it.
var errHelpShown = errors.New("help shown")

// plural returns "1 noun" or "n nouns".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
