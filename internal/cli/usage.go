package cli

import (
	"errors"
	"fmt"
)

const usageText = `xs switches the outbound of an Xray config and restarts the xray user service.

Usage:
  xs [options] <command> [arguments]

Commands:
  add [name] <link|file>   add an outbound or chain from a vless:// link or JSON
  import <config>...       import outbounds from complete Xray configs; creates
                           base.json from the first one when it is missing
  ls                       list outbounds; * marks the active one; +chain marks
                           a profile with support outbounds
  use <name>               switch to an outbound and restart xray
  use --fastest [name...]  probe outbounds and switch to the fastest one
  back                     return to the previous config
  probe [name...]          test outbounds (--stability adds throughput and jitter)
  doctor                   check the installation and configuration
  rm <name>...             remove outbounds
  version                  print the version

Names may be abbreviated to any unique part, including a different case. If
several outbounds match, xs lists them and asks for a longer name.

A JSON profile may be a chain: {"chain": [outbound, ...]}. The first outbound
carries traffic; later outbounds support it, for example a WARP first hop named
by sockopt.dialerProxy. use, probe and ls handle chains like any other profile.

use and back return as soon as the service restarts. Pass --check to wait for
the service to stay up and to fetch --verify-url through it; a config that
fails either check is rolled back.

Options:
  --dir DIR         config directory (env XS_DIR, default <user config dir>/xray)
  --xray-bin PATH   xray binary (env XS_XRAY_BIN, default: xray on PATH,
                    then ~/.local/bin/xray)
  --service NAME    systemd user unit (env XS_SERVICE, default xray)
  --settle D        with --check, how long the service must stay active (default 5s)
  --verify-url URL  with --check, URL fetched through the service after a switch
                    (default https://www.gstatic.com/generate_204)

Run 'xs <command> -h' for the options of a command.
`

// usageError marks an error caused by wrong command-line usage.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return usageError{fmt.Sprintf(format, args...)}
}

// errDone means the command already did everything it needed to (for example
// printed its help) and the program should exit successfully.
var errDone = errors.New("done")
