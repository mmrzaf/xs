# xs

Switch the outbound of an Xray config with one command.

`xs` keeps your shared Xray settings (inbounds, routing, DNS) in one `base.json`
and every server as its own small outbound file. `xs use <name>` combines the
two into `config.json`, validates it, and restarts the xray systemd user
service. It is a short-lived command: no daemon, no database, no state of its
own beyond the files in the Xray config directory.

## Install

```sh
make install          # builds and copies xs to ~/.local/bin
# or
go build -buildvcs=false -o xs ./cmd/xs
```

Requires Go 1.22 or newer to build. The binary has no dependencies.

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
- The active outbound is found by comparing `config.json` with the stored
  outbounds, so there is no separate state file.
- A file may also be a chain profile: `{"chain": [outbound, ...]}`. The first
  outbound carries traffic; later outbounds support it, for example a WARP first
  hop named by `sockopt.dialerProxy`. `use` places the first as `proxy` and keeps
  the support outbounds; `probe` includes all of them.

## Getting started with an existing folder

If `~/.config/xray` already holds one full config per server:

```sh
xs import ~/.config/xray/*.json
xs ls
xs use nl-reality
```

`import` takes the proxy outbound out of each file and stores it under the
file's name. When `base.json` does not exist yet, it is created from the first
file: the proxy outbound is removed, and routing rules that pointed at its old
tag are changed to `proxy`. An outbound identical to one already stored is
skipped, which is how a hand-copied `config.json` is ignored. Files may contain
`//` and `/* */` comments, as Xray allows.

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
| `xs add [name] <link\|file>` | Add an outbound from a `vless://` link, a bare outbound JSON file, or a complete Xray config. The name defaults to the link's `#fragment` or the file name. `--force` replaces an existing one. |
| `xs import <config>...` | Import the proxy outbound of complete Xray configs and create `base.json` if it is missing. `--force` replaces existing outbounds. |
| `xs ls` | List outbounds. `*` marks the active one. |
| `xs use <name>` | Switch to an outbound and restart the service. The name may be abbreviated. |
| `xs use --check <name>` | Also wait for the service to stay up and verify that it passes traffic. |
| `xs use --fastest [name...]` | Probe the outbounds (all by default) and switch to the fastest reachable one. |
| `xs back` | Return to the previous config. Running it again switches forward again. |
| `xs probe [name...]` | Test outbounds and print status and latency, optionally with throughput and jitter. Names may be abbreviated. |
| `xs probe --stability [name...]` | Also transfer bulk data in both directions and sample the connection after the load. |
| `xs probe --json [name...]` | Print the results as JSON instead of a table. |
| `xs use --fastest --stability [name...]` | Pick the outbound with the best sustained throughput instead of the lowest latency. |
| `xs doctor` | Check the config directory, outbounds, xray binary, service and generated config. |
| `xs rm <name>...` | Remove outbounds. Names may be abbreviated. The active outbound needs `--force`. |

Options that go before the command:

| Option | Environment | Default |
| --- | --- | --- |
| `--dir DIR` | `XS_DIR` | `$XDG_CONFIG_HOME/xray`, i.e. `~/.config/xray` |
| `--xray-bin PATH` | `XS_XRAY_BIN` | `xray` on `PATH`, then `~/.local/bin/xray` |
| `--service NAME` | `XS_SERVICE` | `xray` |
| `--settle D` | | `5s` |
| `--verify-url URL` | | `https://www.gstatic.com/generate_204` |

`--settle` and `--verify-url` only apply when `use` or `back` is given
`--check`.

`probe` and `use --fastest` accept `--url` (default
`https://www.gstatic.com/generate_204`), `--timeout` (default `5s`),
`--parallel` (default `8`) and `--attempts` (default `2`). The `--stability`
options are described below.

`xs probe` exits with `1` when no outbound is reachable. A reachable outbound
whose bulk transfer fails is still printed as `ok` in STATUS; the VERDICT and
DETAIL columns explain what happened.

### Abbreviated names

`use`, `probe`, and `rm` accept an exact outbound name or any unique part of
one. Matching is case-insensitive. An exact name wins; otherwise a single
substring match is used. If several names match, xs lists them and changes
nothing:

```sh
xs use 155
# xs: "155" matches more than one outbound:
#   zardasht-155-reality
#   zardasht-155-xhttp
# use a longer name
```

## What `xs use` does

1. Takes an exclusive lock on the config directory, so a timer and a manual
   switch cannot interleave.
2. Builds the config from `base.json` and the outbound.
3. Runs `xray run -test -c` on it. A config xray rejects is never installed.
4. Saves the current `config.json` as `config.json.prev`.
5. Replaces `config.json` atomically and runs `systemctl --user restart xray`.

Without `--check`, that is the whole switch: `xs` returns as soon as
`systemctl restart` succeeds, typically in well under a second. `--check` adds
two post-restart checks:

6. Waits up to `--settle` (default `5s`) for the service to stay active.
7. Fetches `--verify-url` through the service's loopback HTTP or SOCKS inbound.
   A config that starts but does not carry traffic is rolled back too.

If a step fails, the previous `config.json` and `config.json.prev` are
restored, the service is restarted again, and the error includes the last
journal lines. The traffic check is only as good as the URL: a routing rule
that sends `--verify-url` to `direct` (or a server that blocks that
destination) will make a healthy config look broken, and a blocked verify URL
rolls a good config back. Pick a URL that goes through the proxy.

When the generated config is identical to the current one and the service is
active, nothing is touched and the service is not restarted. That makes
`xs use --fastest` safe to run from a timer.

## Probing

Each outbound is tested with its own temporary xray process: a config with one
SOCKS inbound on a free loopback port and only that outbound. `xs` waits for the
port, fetches the probe URL through it, records the time of the request, and
stops the process. The running service is not involved and keeps working. The
whole path is exercised (TLS/REALITY handshake, the server, the destination),
not just a TCP connection to the server port.

```
$ xs probe
probing 3 outbound(s) ...
   NAME        STATUS  LATENCY  DETAIL
*  nl-reality  ok      212ms
   de-ws-cdn   ok      348ms
   fi-grpc     fail    -        timeout
```

The latency is a cold request, including the handshake. `--attempts` (default
2) retries a failed request and keeps the best time; a partial failure is shown
as `212ms (1/2)`. On a terminal a single status line updates as outbounds
finish; the sorted table is the only place results are printed. When stderr is
not a terminal, or with `--json`, no progress is shown.

### Stability

A single request proves reachability, not that an outbound stays usable. Some
servers answer quickly and then collapse after a few hundred kilobytes. Add
`--stability` to transfer bulk data and sample the connection after the load:

```
$ xs probe --stability
probing 3 outbound(s) ...
stability: down+up, 2 MiB per direction, 5 samples, parallel 1
   NAME        STATUS  LATENCY  DOWN       UP         JITTER  VERDICT    DETAIL
 * nl-reality  ok      212ms    14.2 MB/s  9.8 MB/s   4ms     stable     -
   de-ws-cdn   ok      348ms    120 KB/s   90 KB/s    180ms   throttled  down 1.9 MB/s -> 120 KB/s
   fi-grpc     fail    -        -          -          -       unreachable timeout
```

The test uses the same temporary xray instance as the latency check. The
download is split into a burst window (the first 256 KiB) and a sustained
window (after the first 1 MiB, or after half the transfer when the cap is
below 2 MiB). When the sustained rate falls below half the burst rate, the
outbound is reported as throttled. Downloads are fetched in requests of at
most 8 MiB, so `--stability-bytes 16MiB` works with the default endpoint, which
refuses a larger `bytes` parameter. The time limit applies to the whole
direction, not to each chunk.

The upload is timed until the server answers: the local proxy accepts the
request body into its buffers long before the bytes reach the server, so write
progress cannot measure the tunnel. The UP column is therefore an average that
includes the connection setup and is limited by your own uplink. After the
transfers, five small requests show whether it still answers reliably; their
latency spread and any failures are shown in the JITTER column. A transfer
that resets or stalls marks the outbound as broken, but it does not make the
outbound unreachable.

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
| `--baseline` | off | also measure the endpoints directly, without a proxy |
| `--json` | off | print `probe` results as JSON |

`--baseline` adds a `baseline (direct): down ..., up ...` line. If the baseline
is as slow as the outbounds, your own link is the limit and the server numbers
are not comparable. A direct baseline needs the bulk endpoint to be reachable
without the proxy.

`--json` writes one object with a `baseline` (when requested) and an
`outbounds` array; each entry has `name`, `ok`, `state`, `latency_ms`,
`attempts`, `failures`, and optional `down`, `up` and `jitter` objects. Progress
stays on stderr, so the JSON on stdout can be piped.

`xs use --fastest --stability` ranks the outbounds by their slowest sustained
rate and only falls back to a throttled or lossy outbound when nothing better
is reachable. Without `--stability`, `--fastest` still uses latency.

A stability run is sequential (`--parallel 1`) unless you pass `--parallel`
yourself. Parallel bulk transfers share your own uplink, so the rates would
measure the contention instead of the servers.

A full run moves about 4 MiB per outbound (2 MiB down and 2 MiB up), so with
the default `--parallel 1` it can move a few tens of MiB. Lower
`--stability-bytes` on metered or slow servers. Cloudflare can rate-limit
repeated runs, so use your own endpoint when you check often.

## Share links

`xs add` understands `vless://<id>@<host>:<port>?<params>#<name>`.

| Parameter | Handling |
| --- | --- |
| `type` | `tcp` (also `raw`), `ws`, `grpc`, `httpupgrade`, `xhttp` (also `splithttp`). Other transports are rejected with an error. |
| `security` | `none`, `tls`, `reality`. |
| `encryption`, `flow` | Copied to the user entry. `encryption` defaults to `none`. |
| `sni`, `peer`, `host` | TLS/REALITY server name: `sni`, then `peer`, then `host`, then the address when it is a domain. |
| `fp`, `alpn`, `allowInsecure` | TLS fingerprint, ALPN list, certificate verification. `fp` defaults to `chrome` for REALITY. |
| `pbk`, `sid`, `spx`, `pqv` | REALITY public key (required), short id, spider X, ML-DSA-65 verification key. |
| `path`, `host` | WebSocket, HTTPUpgrade, XHTTP and TCP-HTTP-header settings. |
| `headerType=http` | TCP with an HTTP header. |
| `serviceName`, `mode`, `authority` | gRPC settings. |
| `mode`, `extra` | XHTTP mode and the `extra` JSON object. |

Parsing is tolerant of what link generators produce: IPv6 hosts, upper-case
scheme and parameter names, unescaped `?` in paths, a stray `/` before the query,
and fragments with characters that are not valid percent-encoding. The name is
reduced to letters, digits, `.`, `_` and `-`; when nothing usable remains it is
`<host>-<port>`.

## Troubleshooting

- **`probe` says timeout, but the outbound works in the browser.** Try
  `--timeout 10s --attempts 3`. The service's routing and DNS may also differ
  from the temporary probe instance.
- **A stability row shows `HTTP 403`.** The default Cloudflare download
  endpoint refuses huge `bytes` parameters; `xs` chunks at 8 MiB and should not
  hit it. A custom `--stability-url`, a blocked outbound IP or rate limiting can
  still produce 403. Use your own endpoint.
- **DOWN is fine, UP is zero or much slower.** The upload is limited by your
  own uplink. Run with `--baseline` to see the direct rate, or use
  `--stability-mode down` if you only care about download. Changing between
  mobile networks and comparing the same outbounds is often more informative
  than one run.
- **`use --check` rolls back even though the server is up.** The verify URL was
  blocked or routed `direct`. Pick `--verify-url`, or drop `--check` to skip
  the post-restart checks. The error includes the last journal lines.
- **`xs doctor`** checks the directory, base, outbounds, binary, service and
  generated config in one pass.

## Notes

- `xs` manages a systemd **user** service (`systemctl --user`).
- Validation runs the xray binary in `xs`'s own environment. If your unit sets
  `XRAY_LOCATION_ASSET` for the geo files, export it for `xs` too, or place the
  files where xray looks by default (next to the binary).
- Files are written with mode `0600`, since they contain server credentials.
- `use` and `back` lock the config directory, so concurrent runs serialize
  instead of racing.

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
internal/probe      temporary-instance reachability, throughput and jitter probing
internal/xray       xray binary and systemd user unit
internal/switcher   config installation, restart and rollback
internal/jsonx      JSON-with-comments helpers
internal/testutil   fakes and helpers used only by tests
```

## License

MIT. See [LICENSE](LICENSE).

