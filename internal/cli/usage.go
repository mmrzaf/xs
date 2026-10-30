package cli

import (
	"errors"
	"fmt"
)

const usageText = `xs switches the outbound of an Xray config and restarts the xray user service.

Usage:
  xs [options] <command> [arguments]

Commands:
  add [name] <link|file>   add an outbound from a vless:// link or a JSON file
  import <config>...       import outbounds from complete Xray configs; creates
                           base.json from the first one when it is missing
  ls                       list outbounds; * marks the active one
  use <name>               switch to an outbound and restart xray
  use --fastest [name...]  probe outbounds and switch to the fastest one
  back                     return to the previous config
  probe [name...]          test outbounds (--stability adds throughput and jitter)
  doctor                   check the installation and configuration
  rm <name>...             remove outbounds
  version                  print the version

Names may be abbreviated to any unique part, including a different case. If
several outbounds match, xs lists them and asks for a longer name.

Options:
  --dir DIR         config directory (env XS_DIR, default <user config dir>/xray)
  --xray-bin PATH   xray binary (env XS_XRAY_BIN, default: xray on PATH,
                    then ~/.local/bin/xray)
  --service NAME    systemd user unit (env XS_SERVICE, default xray)
  --settle D        how long a restarted service must stay active (default 5s)
  --verify-url URL  URL fetched through the service after a switch
                    (default https://www.gstatic.com/generate_204)
  --no-verify       do not check that the service passes traffic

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
