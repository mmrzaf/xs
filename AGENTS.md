# xs

Switches the outbound of an Xray config with one command. Go, standard library only, no daemon and no state beyond the files in the Xray config directory. [README.md](README.md) is the specification, including what xs deliberately does not do.

## The live service

The `xray` user service carries this machine's traffic. Against `~/.config/xray`, run only `ls`, `doctor` and `probe`. Test `use`, `back`, `add`, `import` and `rm` with `--dir <scratch> --service <throwaway unit>`: a unit in `$XDG_RUNTIME_DIR/systemd/user/` needs no daemon-reload and is gone at reboot. Leave `make install` to the owner.

## Checks

`go test ./internal/<pkg>` while working, `make test` (race detector) at the end. The unit tests fake systemd, so check a change to switching or rollback end to end as above.

## Rules

- A config that xray rejects is never installed, and a failed or interrupted switch restores the previous one.
- Probing leaves the running service alone, opens no port and writes no credentials to disk.
- An ambiguous name changes nothing, and `rm` wants the full name.
- Exit codes are an interface: 0 success, 1 failure, 2 wrong usage, 130 interrupted.
- To provoke a real crash, use an inbound on 192.0.2.1. A port already in use does not crash xray.
