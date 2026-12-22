# copier

One clipboard for desktops, servers and agents. `copier serve` is the relay; every other machine
runs the same binary as a client. Status: early, one user, the protocol can still change.

## Build and test
Dev environment: the Nix flake. The make verbs enter it when needed; `make help` lists them.

- `make test go|cli|wayland|x11` runs one suite. The first three are in `make check`; x11 is in
  `make check full`, because it needs GTK and a virtual display.
- The CLI tests and `TestExpiredMountGoesAway` need `/dev/fuse` and the system's setuid `fusermount3`.
- After a `go.mod` change: `make fix`, then set the new `vendorHash` in `nix/package.nix` (build with
  `lib.fakeHash` to see it).
- `make demo` records the README pictures. It starts its own headless shale desktops.

## Rules for this repo
- Never test against the live desktop: unset `DISPLAY` and `WAYLAND_DISPLAY`, and set
  `XDG_STATE_HOME`, `XDG_CONFIG_HOME` and `XDG_RUNTIME_DIR` to a temporary directory.
- `wayland_clipboard.py` and `native_clipboard.py` are joined into one script at run time, in that
  order. Names from the first are free in the second.
- Clipboard data is secret. Keep it out of arguments, logs and error messages, and give every new
  file under the state directory an expiry in `cleanState`.
- Names, sizes and types in an offer come from another machine: check them in `packetOffer`.
- A copy must stay idempotent: a retry with the same ID returns the first result.
- One problem with the local clipboard must never stop sync from receiving.

## Folder map
- `relay.go`, `chunk_relay.go`: the server: revisions, tokens, byte cache.
- `client.go`, `transfer.go`, `offers.go`: copies, uploads, the source agent.
- `desktop.go` and the two Python files: sync and the native clipboard.
- `lazyfs.go`: the FUSE folder that downloads files when they are opened.
