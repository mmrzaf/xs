# Changelog

## 0.2.0 (2027-01-01)

* **Faster stability test.** Broken outbounds no longer hold up the others. All are checked side by side with a small
  transfer, a transfer that stands still for `--timeout` ends the test of that outbound, and only the ones that pass are
  measured, still one at a time. Four outbounds of which three are broken went from 106 to 11 seconds.
* **Dead outbounds fail sooner.** A latency request waits at most a second for the one before it instead of its timeout.
* **Works with xray 26.12.** That version refuses servers in a `vnext` or `servers` list, which is what `xs add` wrote
  for every share link. xs now writes the address directly into `settings`, and converts stored and imported outbounds
  when it reads them. xray 25.9.11 or newer is required.
* **`slow` verdict.** An outbound that still transfers when the time is up is slow, with its rate, instead of broken.
* **A hint to switch** when the active outbound fails the probe and another one works.
* **`xs mv`** renames an outbound, **`xs ls --names`** prints bare names, and **`xs completion`** completes commands,
  options and outbound names in bash.
* **`xs ls`** shows the peer of a WireGuard outbound instead of its own address in the tunnel.

For scripts: `state` in the JSON report can be `slow`, and a transfer can have `timed_out`. After a failure, the transfers
and samples that were not made are missing from the report.

## 0.1.0 (2026-12-23)

The first release: `add`, `import`, `ls`, `use`, `back`, `probe`, `doctor` and `rm`.
