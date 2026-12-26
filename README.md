# copier

**One clipboard for your desktops, servers and agents.** Copy on the laptop, paste on the workstation. An agent copies a screenshot
on one machine, and another agent reads it on the next one. For people who work on more than one Linux machine.

![The laptop copies a screenshot with grim and wl-copy. wl-paste on the workstation shows the same picture.](docs/demo/desktops.gif)

**Docs: [docs.omega24.dev/copier](https://docs.omega24.dev/copier/)**

## What it does

- **Works with the keys you have.** `copier sync` passes on what you copy on a desktop, on Wayland and on X11.
- **Text, pictures and files.** Files appear on the other desktop as normal files, and download when a program reads them.
- **No desktop needed.** `copier copy` and `copier paste` use the same clipboard from a server or a script.
- **Boards.** Give agents a board and a token of their own: they cannot see your desktop's.
- **Notes and history.** A copy can carry a note, and `copier paste` can wait for the next one.
- **Your own relay.** One machine passes the copies on, through SSH or TLS. Nothing goes to somebody else's server.

## Install

```sh
nix profile install github:0mega24/copier       # Nix
go install github.com/0mega24/copier@latest     # Go 1.27
```

Pasting files on a desktop also needs `fusermount3` (package `fuse3`). More in [Install](https://docs.omega24.dev/copier/install/).

## First use

One machine that is always on runs the relay:

```sh
mkdir -p ~/.config/copier
(umask 077; copier token > ~/.config/copier/tokens)
copier serve --token-file ~/.config/copier/tokens
```

It listens on `127.0.0.1:2587`. On each desktop, open a tunnel to it, put the token in a file, and
start `sync`:

```sh
ssh -N -L 2587:127.0.0.1:2587 server
```

```sh
copier join http://127.0.0.1:2587 --token-file token
copier sync   # add this to the autostart of your desktop
```

Without a desktop, `copier copy` and `copier paste` use the same clipboard:

```sh
make test 2>&1 | copier copy --note "42 tests passed"
copier paste
```

## Status

copier is young. It works and is tested on Linux, but commands and the protocol can still change. Use the same version on all
machines.

> [!IMPORTANT]
> There is no end-to-end encryption: the relay can read what you copy. Run it on a machine that you trust.

## Docs

- [Quick start](https://docs.omega24.dev/copier/quick-start/): tokens, TLS, a systemd unit
- [Agents](https://docs.omega24.dev/copier/agents/): their own board, waiting for results, `xclip` and `wl-copy` stand-ins
- [Files and folders](https://docs.omega24.dev/copier/files/): how they travel, and the limits
- [Commands](https://docs.omega24.dev/copier/commands/): options and limits
- [Security](https://docs.omega24.dev/copier/security/): who can read what, and for how long
- [How it works](https://docs.omega24.dev/copier/how-it-works/)

## Build and contribute

```sh
make install   # to ~/.local/bin, needs Nix
make check     # format, lint, all tests: also on a hidden Wayland and X11 desktop
make help      # the other targets
```

## License

MIT, see [LICENSE](LICENSE).
