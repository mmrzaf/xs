# xs

Switch the outbound of an Xray config with one command.

`xs` keeps your shared Xray settings (inbounds, routing, DNS) in one `base.json`
and every server as its own small outbound file. `xs use <name>` combines the
two into `config.json`, validates it, and restarts the xray systemd user
service. It is a short-lived command: no daemon, no database, no state of its
own beyond the files in the Xray config directory.

What it deliberately does not do: run or update xray, edit routing rules, fetch
subscriptions, manage the system-wide service, or switch by itself. A timer that
runs `xs use --fastest` is the way to automate it.

## Install

```sh
make install          # builds and copies xs to ~/.local/bin
# or
go build -buildvcs=false -o xs ./cmd/xs
```

Requires Go 1.22 or newer to build, and Linux with systemd 251 or newer and xray
25.9.11 or newer to run.

For tab completion of commands, options and outbound names in bash, add this to
`~/.bashrc`:

```sh
eval "$(xs completion)"
```

## Layout

```
~/.config/xray/
  base.json              everything except the proxy outbound
  outbounds/
    nl-reality.json      one outbound object per file
    de-ws-cdn.json
  config.json            generated; read by the xray service
  config.json.prev       the config that was active before the last switch
```

- Every stored outbound is written with the tag `proxy`. Routing rules in
  `base.json` that send traffic through the proxy must use
  `"outboundTag": "proxy"`.
- `config.json` is `base.json` with the chosen outbound placed first in
  `outbounds` (Xray uses the first outbound as the default route). Other
  outbounds in `base.json`, such as `direct` and `block`, are kept.
- The active outbound is found by comparing the outbounds in `config.json` with
  the stored ones, so there is no separate state file.
- A file may also be a chain profile: `{"chain": [outbound, ...]}`. The first
  outbound carries traffic; later outbounds support it, for example a WARP first
  hop named by `sockopt.dialerProxy`. The support outbounds keep their tags and
  replace outbounds of `base.json` with the same tag.
- A first hop that several servers share can live in `base.json` instead.
  `use` refuses an outbound that dials through a tag defined in neither place:
  xray itself accepts such a config and then fails every connection.
- A file may keep its server in a `vnext` or `servers` list. xray 26.12 refuses
  that form, so xs puts the address directly into `settings` when it writes one.

## Getting started with an existing folder

If `~/.config/xray` already holds one full config per server:

```sh
xs import ~/.config/xray/*.json
xs ls
xs use nl-reality
```

`import` takes the proxy outbound out of each file, together with the outbounds
it dials through, and stores it under the file's name. When `base.json` does not
exist yet, it is created from the first file: the imported outbounds are removed,
and routing rules that pointed at the proxy outbound's old tag are changed to
`proxy`. An outbound identical to one already stored is skipped, which is how a
hand-copied `config.json` is ignored. Files may contain `//`, `#` and `/* */`
comments, as Xray allows.

The systemd user unit has to start xray with the generated file:

```ini
# ~/.config/systemd/user/xray.service
[Unit]
Description=Xray
After=network-online.target

[Service]
ExecStart=%h/.local/bin/xray run -c %h/.config/xray/config.json
Restart=on-failure

[Install]
WantedBy=default.target
```

To keep the service running after logout and start it at boot, run
`loginctl enable-linger $USER` once.

## Commands

| Command | What it does |
| --- | --- |
| `xs add [name] <link\|file\|->` | Add an outbound from a `vless://` link, a JSON file (a bare outbound, a chain, or a complete Xray config), or either of those on standard input. The name defaults to the link's `#fragment` or the file name. `--force` replaces an existing one. |
| `xs import <config>...` | Import the proxy outbound of complete Xray configs and create `base.json` if it is missing. `--force` replaces existing outbounds. |
| `xs ls` | List outbounds. `*` marks the active one, `+chain` one with support outbounds. `--names` prints only the names, for scripts. |
| `xs use <name>` | Switch to an outbound and restart the service. |
| `xs use --fastest [name...]` | Probe the outbounds (all by default) and switch when one is clearly faster than the active one. |
| `xs back` | Return to the previous config. Running it again switches forward again. |
| `xs probe [name...]` | Test outbounds and print status and latency. `--stability` adds throughput and jitter, `--json` prints JSON instead of a table. |
| `xs doctor` | Check the config directory, outbounds, xray binary, service and generated config, and say how to fix what is wrong. |
| `xs mv <name> <new name>` | Rename an outbound. The service is not affected, even when it is the active one. |
| `xs rm <name>...` | Remove outbounds. The active one needs `--force`. |
| `xs completion` | Print a bash completion script. |

`xs help <command>` lists a command's options.

`add` and `import` check every outbound with xray before storing it, so a link
that your xray version no longer supports is refused with xray's reason. A link
on the command line ends up in the shell history; `xs add -` reads it from
standard input instead, for example `wl-paste | xs add -`.

Options that go before the command:

| Option | Environment | Default |
| --- | --- | --- |
| `--dir DIR` | `XS_DIR` | `$XDG_CONFIG_HOME/xray`, i.e. `~/.config/xray` |
| `--xray-bin PATH` | `XS_XRAY_BIN` | `xray` on `PATH`, then `~/.local/bin/xray` |
| `--service NAME` | `XS_SERVICE` | `xray` |

`use` and `back` accept `--check`, and with it `--settle` (default `5s`) and
`--verify-url` (default `https://www.gstatic.com/generate_204`, empty to skip the
traffic check).

`probe` and `use --fastest` accept `--url` (default
`https://www.gstatic.com/generate_204`), `--timeout` (default `5s`),
`--parallel` (default `8`) and `--attempts` (default `2`). The `--stability`
options are described below.

Exit codes: `0` success, `1` failure, `2` wrong usage, `130` interrupted.
`xs probe` exits with `1` when no outbound is reachable. A reachable outbound
whose bulk transfer fails is still printed as `ok` in STATUS; the VERDICT and
DETAIL columns explain what happened.

### Abbreviated names

`use`, `probe` and `mv` accept an exact outbound name or any unique part of one,
in any case. An exact name wins. If several names match, xs lists them and
changes nothing:

```sh
xs use 42
# xs: "42" matches more than one outbound:
#   harbor-42-reality
#   harbor-42-xhttp
# use a longer name
```

`rm` cannot be undone, so it wants the full name and answers a part of one with
the command that spells it out.

## What `xs use` does

1. Takes an exclusive lock on the config directory, so a timer and a manual
   switch cannot interleave.
2. Builds the config from `base.json` and the outbound.
3. Runs `xray run -test -c` on it. A config xray rejects is never installed.
4. Saves the current `config.json` as `config.json.prev`.
5. Replaces `config.json` atomically and runs `systemctl --user restart xray`.

Without `--check`, that is the whole switch: `xs` returns as soon as
`systemctl restart` succeeds. `--check` adds two checks after the restart:

6. Watches the service for `--settle`. A crash counts even when systemd has
   already started the service again.
7. Fetches `--verify-url` through the first HTTP or SOCKS inbound that listens on
   loopback, with one retry. When there is no such inbound, xs says that traffic
   was not checked.

If a step fails, or you press Ctrl-C during the checks, the previous
`config.json` and `config.json.prev` are restored and the service is restarted
again. The traffic check is only as good as the URL: a routing rule that sends
`--verify-url` to `direct` makes a dead server look healthy, and a blocked URL
rolls a good config back. Pick a URL that goes through the proxy.

When the service already runs the generated config, nothing is touched and the
service is not restarted; `--check` then only checks the traffic. A service that
is older than `config.json` does not count as running it, so repeating a switch
that was killed halfway completes it.

## Probing

Each outbound is tested with its own temporary xray process, which runs only that
outbound and whatever it dials through. `xs` talks to it over a socket in a
private temporary directory and hands it the config on standard input, so
nothing listens on a port and no credentials are written to disk. The running
service is not involved and keeps working. The whole path is exercised
(TLS/REALITY handshake, the server, the destination), not just a TCP connection
to the server port.

```
$ xs probe
probing 3 outbounds ...
   NAME        STATUS  LATENCY  DETAIL
*  nl-reality  ok      212ms
   de-ws-cdn   ok      348ms    1 of 2 requests failed
   fi-grpc     fail    -        dial tcp 192.0.2.7:443: connect: connection refused
```

The latency is a cold request, including the handshake. Each outbound gets
`--attempts` requests (default 2) and the best time counts. The next request
does not wait more than a second for the one before it, so a dead outbound costs
little more than one `--timeout`. When all requests fail, DETAIL shows the reason
from xray's log if there is one. When the active outbound fails and another one
works, the last line says how to switch.

On a terminal, a status line shows the progress until the sorted table is
printed. Ctrl-C prints the outbounds that were finished.

### Choosing the fastest

`xs use --fastest` stays with the active outbound unless another one is clearly
better: at least 20% and 20 ms lower latency, or with `--stability` a 25% higher
sustained rate. An outbound that is unreachable or degraded always loses to one
that is not. Two runs against the same server differ by more than a few
milliseconds, and every switch drops the open connections, so without this rule
a timer would keep restarting the service for nothing. To pick an outbound
regardless of the active one, use `xs probe` and `xs use <name>`.

### Stability

A single request proves reachability, not that an outbound stays usable. Some
servers answer quickly and then collapse after a few hundred kilobytes. Add
`--stability` to transfer bulk data and sample the connection after the load:

```
$ xs probe --stability
probing 3 outbounds ...
stability: down+up, 2 MiB per direction, 5 samples, 1 at a time
   NAME        STATUS  LATENCY  DOWN       UP        JITTER  VERDICT      DETAIL
*  nl-reality  ok      212ms    14.2 MB/s  9.8 MB/s  4ms     stable
   de-ws-cdn   ok      348ms    -          -         -       broken       down: stalled after 50 KiB
   fi-grpc     fail    -        -          -         -       unreachable  timeout
```

The test has two steps, so that broken outbounds do not cost much time:

1. **Check.** All outbounds are checked side by side. After the latency requests
   each one transfers a little data, 256 KiB down and 128 KiB up. That is enough
   to run into the filters that let small requests pass and then cut the
   connection.
2. **Measure.** Only the outbounds that passed are measured, one at a time,
   because bulk transfers that share your link would measure the contention.

A transfer that stands still for `--timeout` has failed, and nothing more is
tested on that outbound. An upload shows no progress of its own, so it counts as
standing still when it takes much longer than its check suggested.

The download is split into a burst window (the first 256 KiB) and a sustained
window (after the first 1 MiB, or after half the transfer when the cap is
below 2 MiB). When the sustained rate falls below half the burst rate, the
outbound is reported as throttled. Downloads are fetched in requests of at
most 8 MiB, so `--stability-bytes 16MiB` works with the default endpoint, which
refuses a larger `bytes` parameter. The time limit applies to the whole
direction, not to each chunk. An outbound that is still transferring when the
time is up is reported as slow, with the rate it had.

The upload is timed until the server answers: the local proxy accepts the
request body into its buffers long before the bytes reach the server, so write
progress cannot measure the tunnel. The UP column is therefore an average. After
the transfers, five small requests show whether the outbound still answers
reliably; their latency spread is the JITTER column, and lost ones are in DETAIL.

| VERDICT | Meaning |
| --- | --- |
| `stable` | passed everything |
| `throttled` | started fast and then slowed sharply |
| `slow` | still transferring when `--stability-time` was up |
| `lossy` | a small request failed after the load |
| `broken` | a transfer failed |
| `unreachable` | no request succeeded |

Without `--stability`, a working outbound has the JSON `state` `reachable`.

The bulk transfer goes to Cloudflare's speed-test endpoints by default:
`https://speed.cloudflare.com/__down?bytes=...` for downloads and
`https://speed.cloudflare.com/__up` for uploads. Point `--stability-url` and
`--stability-upload-url` at your own file and upload endpoint when you would
rather not use them, for example when a server cannot reach Cloudflare. A
custom endpoint has to serve (or accept) at least `--stability-bytes` bytes;
redirects are not followed for the bulk transfer.

| Option | Default | What it does |
| --- | --- | --- |
| `--stability` | off | enable the bulk transfer and jitter test |
| `--stability-mode` | `both` | `down`, `up` or `both` |
| `--stability-bytes` | `2MiB` | bytes per direction; accepts `4MiB`, `500KB`, plain bytes |
| `--stability-time` | `20s` | time limit per direction |
| `--stability-samples` | `5` | requests in the jitter series |
| `--jitter-url` | `--url` | URL for the latency samples |
| `--stability-url` | Cloudflare | download URL |
| `--stability-upload-url` | Cloudflare | upload URL |
| `--baseline` | off | `probe` only: also measure the endpoints directly, without a proxy |

`--baseline` adds a `baseline (direct): down ..., up ...` line. If the baseline
is as slow as the outbounds, your own link is the limit and the server numbers
are not comparable. A direct baseline needs the bulk endpoint to be reachable
without the proxy.

`--json` writes one object with a `baseline` (when requested) and an
`outbounds` array; each entry has `name`, `ok`, `state`, `latency_ms`,
`attempts`, `failures`, and optional `down`, `up`, `jitter` and `error`. A
transfer that ran out of time has `timed_out`. No progress is shown with it.

`xs use --fastest --stability` ranks the outbounds by their slowest sustained
rate and only falls back to a throttled, slow or lossy outbound when nothing
better is reachable.

`--parallel` sets how many outbounds are checked at the same time. If you pass it
together with `--stability`, that many are also measured at the same time.

A full run moves about 4.4 MiB per working outbound: 2 MiB in each direction and
the check. Lower `--stability-bytes` on metered or slow servers. Cloudflare can
rate-limit repeated runs, so use your own endpoint when you check often.

## Share links

`xs add` understands `vless://<id>@<host>:<port>?<params>#<name>`.

| Parameter | Handling |
| --- | --- |
| `type` | `tcp` (also `raw`), `ws`, `grpc`, `httpupgrade`, `xhttp` (also `splithttp`). Other transports are rejected with an error. |
| `security` | `none`, `tls`, `reality`. |
| `encryption`, `flow` | Copied to the settings. `encryption` defaults to `none`. |
| `sni`, `peer`, `host` | TLS/REALITY server name: `sni`, then `peer`, then `host`, then the address when it is a domain. |
| `fp`, `alpn` | TLS fingerprint and ALPN list. `fp` defaults to `chrome` for REALITY. |
| `pcs`, `vcn`, `ech` | Pinned certificate hash, certificate name to verify, ECH config. |
| `allowInsecure` | Copied, but current xray versions refuse it; ask the provider for a link with `pcs`. |
| `pbk`, `sid`, `spx`, `pqv` | REALITY public key (required), short id, spider X, ML-DSA-65 verification key. |
| `path`, `host` | WebSocket, HTTPUpgrade, XHTTP and TCP-HTTP-header settings. |
| `headerType=http` | TCP with an HTTP header. |
| `serviceName`, `mode`, `authority` | gRPC settings. |
| `mode`, `extra` | XHTTP mode and the `extra` JSON object. |
| `fm` | The `finalmask` JSON object. |

xs names the parameters it does not know, because xray would ignore them
silently and the outbound may not work without them.

Parsing is tolerant of what link generators produce: IPv6 hosts, upper-case
scheme and parameter names, unescaped `?` in paths, a stray `/` before the query,
and fragments with characters that are not valid percent-encoding. The name is
reduced to letters, digits, `.`, `_` and `-`; when nothing usable remains it is
`<host>-<port>`.

## Troubleshooting

- **`probe` says timeout, but the outbound works in the browser.** Try
  `--timeout 10s --attempts 3`. The service's DNS settings and routing are not
  part of the probe, which may make a difference.
- **`probe` says `connection closed`.** The server accepted the connection and
  hung up without xray logging a reason. Wrong credentials, a wrong REALITY key
  and a server that cannot reach the destination all look like this.
- **A stability row shows `HTTP 403` or `HTTP 429`.** The endpoint refuses the
  outbound's address or limits its rate. Use your own endpoint.
- **`broken` with `stalled`, but the outbound works.** The link may pause for
  longer than `--timeout`, as mobile networks do. Try `--timeout 15s`.
- **DOWN is fine, UP is much slower.** The upload is limited by your own uplink.
  Run with `--baseline` to see the direct rate, or use `--stability-mode down` if
  you only care about download.
- **`use --check` rolls back even though the server is up.** The server may not
  reach the verify URL. Pick another `--verify-url`, or drop `--check` to skip
  the checks.
- **Switching has no effect.** `xs doctor` tells whether the service reads the
  `config.json` that xs writes, and whether it was restarted since.

## Notes

- `xs` manages a systemd **user** service (`systemctl --user`).
- Validation runs the xray binary in `xs`'s own environment. If your unit sets
  `XRAY_LOCATION_ASSET` for the geo files, export it for `xs` too, or place the
  files where xray looks by default (next to the binary).
- Files are written with mode `0600`, since they contain server credentials.
- Every command that changes files locks the config directory, so concurrent runs
  wait for each other instead of racing.

## Development

```sh
make test      # go vet + go test -race
make build     # builds ./xs from ./cmd/xs
```

The tests run the probe against a stand-in xray process, so they need no real
xray binary and no network. `.github/workflows/ci.yml` runs gofmt, vet and the
race tests on every push.

Code layout:

```
cmd/xs              entry point
internal/cli        command line and command implementations
internal/outbound   Xray outbound model, naming and config assembly
internal/store      on-disk config layout and active-outbound detection
internal/link       vless:// share-link parser
internal/probe      temporary xray instances; reachability, throughput and jitter
internal/xray       xray binary and systemd user unit
internal/switcher   config installation, restart and rollback
internal/jsonx      JSON-with-comments helpers
internal/testutil   fakes and helpers used only by tests
```

## License

MIT. See [LICENSE](LICENSE).
