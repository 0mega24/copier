<h1 align="center">copier</h1>

<p align="center">
  <b>One clipboard for your desktops, servers and agents.</b><br>
  Copy on the laptop, paste on the workstation. An agent copies a screenshot on one machine,<br>
  and another agent reads it on the next one.
</p>

<p align="center">
  <a href="https://github.com/0mega24/copier/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/0mega24/copier/ci.yml?branch=main&style=flat-square&label=CI"></a>
  <img alt="status: early development" src="https://img.shields.io/badge/status-early%20development-orange?style=flat-square">
  <a href="go.mod"><img alt="Go 1.27" src="https://img.shields.io/badge/Go-1.27-blue?style=flat-square"></a>
  <a href="LICENSE"><img alt="license: MIT" src="https://img.shields.io/badge/license-MIT-green?style=flat-square"></a>
</p>

<p align="center">
  <img alt="The laptop copies a screenshot with grim and wl-copy. wl-paste on the workstation shows the same picture." src="docs/demo/desktops.gif" width="100%">
</p>

> [!NOTE]
> copier is young. It works and is tested on Linux, but commands and the protocol can still change.
> Use the same version on all machines. There is no end-to-end encryption: the relay can read what
> you copy.

Docs: **<https://docs.omega24.dev/copier/>**

## Install

```sh
nix profile install github:0mega24/copier       # Nix
go install github.com/0mega24/copier@latest     # Go 1.27
```

Pasting files on a desktop also needs `fusermount3` (package `fuse3`).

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

## Docs

- [Install](https://docs.omega24.dev/copier/install/)
- [Quick start](https://docs.omega24.dev/copier/quick-start/): tokens, TLS, a systemd unit
- [Agents](https://docs.omega24.dev/copier/agents/): their own board, waiting for results, `xclip` and `wl-copy` stand-ins
- [Files and folders](https://docs.omega24.dev/copier/files/)
- [Commands](https://docs.omega24.dev/copier/commands/): options and limits
- [Security](https://docs.omega24.dev/copier/security/)
- [How it works](https://docs.omega24.dev/copier/how-it-works/)

## Build from source

```sh
make install   # to ~/.local/bin, needs Nix
make check     # format, lint, all tests: also on a hidden Wayland and X11 desktop
make help      # the other targets
```

## License

[MIT](LICENSE)
