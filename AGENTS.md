# copier

One clipboard for desktops, servers and agents. `copier serve` is the relay; every other machine
runs the same binary as a client. Status: early, one user, the protocol can still change.

## Build and test
Dev environment: the Nix flake. The make verbs enter it when needed; `make help` lists them.

- `make test go|wayland|x11` runs one suite. The last two use a real desktop that nobody sees, with
  `wl-copy` and `xclip` as the other programs.
- The tests with mounted files need `/dev/fuse` and the system's setuid `fusermount3`.
- The test binary is also copier (`TestMain`), so tests start real background processes.
- After a `go.mod` change: `make fix`, then set the new `vendorHash` in `nix/package.nix` (build with
  `lib.fakeHash` to see it).
- `make demo` records the README pictures. It starts its own headless shale desktops.

## Rules for this repo
- Never test against the live desktop: unset `DISPLAY` and `WAYLAND_DISPLAY`, and set
  `XDG_STATE_HOME`, `XDG_CONFIG_HOME` and `XDG_RUNTIME_DIR` to a temporary directory.
- `wayland.go` and `x11.go` only move bytes. A rule about what is copied goes in `desktop.go`.
- Do not destroy Wayland offers: `selected` in `wayland.go` says what the library does then.
- Clipboard data is secret. Keep it out of arguments, logs and error messages, and give every new
  file under the state directory an expiry in `cleanState`.
- Names, sizes and types in an offer come from another machine: check them in `Offer.check`.
- A copy must stay idempotent: a retry with the same ID returns the first result.
- One problem with the local clipboard must never stop sync from receiving.

## Folder map
- `offer.go`: what a copy is, and the record of this machine's own copies.
- `relay.go`, `chunks.go`: the server: boards, tokens, revisions, the bytes on disk.
- `client.go`, `transfer.go`: requests, upload, download, the agent that sends large copies.
- `sync.go`: the loop that keeps a desktop and a board the same.
- `desktop.go`: the desktop clipboard. `wayland.go` and `x11.go` implement `display`.
- `mount.go`: the FUSE folder that downloads files when they are read.
- `background.go`: starts the hidden commands `own`, `mount` and `agent`.
- `commands.go`, `standin.go`, `history.go`: the command line.
