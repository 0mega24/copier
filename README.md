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
  <a href="#demo">Demo</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#install">Install</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#quick-start">Quick start</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#agents">Agents</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#files">Files</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#security">Security</a>
  &nbsp;&nbsp;|&nbsp;&nbsp;
  <a href="#how-it-works">How it works</a>
</p>

> [!NOTE]
> copier is young. It works and is tested on Linux, but commands and the protocol can still change.
> Use the same version on all machines.

## Demo

### Two desktops, one clipboard

A screenshot on the laptop, then a normal paste on the workstation. `copier sync` runs on both.

<p align="center">
  <img alt="The laptop copies a screenshot with grim and wl-copy. wl-paste on the workstation shows the same picture." src="docs/demo/desktops.gif" width="100%">
</p>

### Two agents, two machines

`vm-2` waits for proof. `vm-1` copies a screenshot with a note. No desktop, no shared disk, no SSH
between the two.

<p align="center">
  <img alt="vm-2 runs copier paste --after 1 and waits. vm-1 copies login.png with a note. vm-2 gets the picture and lists the history." src="docs/demo/agents.gif" width="100%">
</p>

## Install

copier is one binary without runtime dependencies. Files that you paste on a desktop also need
`fusermount3`, which most distributions have (package `fuse3`).

```sh
nix profile install github:0mega24/copier       # Nix
go install github.com/0mega24/copier@latest     # Go 1.27
```

From source, with the Nix dev shell:

```sh
git clone https://github.com/0mega24/copier && cd copier
make install   # to ~/.local/bin
```

## Quick start

One machine that is always on runs the relay. The others connect to it.

**1. The relay.** Make one token for your desktops and one for your agents. The word after a token
limits it to that board:

```sh
mkdir -p ~/.config/copier
(umask 077; echo "$(copier token)"; echo "$(copier token) agents") > ~/.config/copier/tokens
copier serve --token-file ~/.config/copier/tokens
```

**2. A tunnel.** The relay listens on `127.0.0.1:2587`, so SSH is enough to reach it:

```sh
ssh -N -L 2587:127.0.0.1:2587 server
```

Or give the relay a certificate with `--listen :2587 --tls-cert cert.pem --tls-key key.pem`.

**3. The desktops.** Put the first token in a file on each one, then:

```sh
copier join http://127.0.0.1:2587 --token-file token
copier sync   # add this to the autostart of your desktop
```

Now copy and paste as always. Text, pictures, HTML, files and formats of single programs all travel.

<details>
<summary>systemd unit for the relay</summary>

```ini
# ~/.config/systemd/user/copier.service
[Unit]
Description=copier relay

[Service]
ExecStart=%h/.local/bin/copier serve --token-file %h/.config/copier/tokens
Restart=on-failure
UMask=0077

[Install]
WantedBy=default.target
```

```sh
systemctl --user enable --now copier
loginctl enable-linger   # keep it on after you log out
```

</details>

| Command | Does |
|---|---|
| `copier copy [FILE...]` | Copy standard input, or files and folders |
| `copier paste` | Write the newest copy to standard output |
| `copier paste --files DIR` | Download copied files to a new folder |
| `copier history` | List the last 100 copies: time, machine, type, size, note |
| `copier sync` | Keep a desktop and the board the same |
| `copier join URL` | Save the relay, token and board of this machine |
| `copier serve` | Run the relay |

`copier COMMAND --help` lists the options.

## Agents

Give agents their own board and token. They can hand each other results, and cannot see your desktop.

```sh
copier join http://127.0.0.1:2587 --token-file agent-token --board agents
```

One agent leaves proof and can shut its machine down:

```sh
copier copy --note "login page renders" --file login.png
make test 2>&1 | copier copy --note "42 tests passed"
```

Another one picks it up:

```sh
copier history --json                # what is there: revision, type, size, note
copier paste --revision 7 > shot.png # one of the last 100 copies
copier paste --after 7 > shot.png    # wait until there is something newer than revision 7
```

You can look at the agents' board from your desktop at any time:

```sh
copier paste --board agents --local   # puts it on your clipboard
```

Tools that call `xclip`, `wl-copy` or `wl-paste` can use the shared clipboard too, also on a server
without a desktop:

```sh
alias xclip='copier xclip' wl-copy='copier wl-copy' wl-paste='copier wl-paste'
```

## Files

Copy files in your file manager, or with `copier copy report.pdf photos/`. On the other desktop they
appear as normal files in a read-only folder. **A file downloads when a program reads it**, in parts of
1 MiB: to read the end of a 3 GiB image moves 1 MiB, not 3 GiB.

- A copy up to 32 MiB goes to the relay at once. Its machine can go offline.
- A larger one stays on its machine, which sends the parts that somebody reads. Keep it on.
- When a file changes after the copy, reading it fails. You never get half of one version and half
  of another.
- A copy has at most 16 GiB and 4096 files. It keeps names, folders and the executable bit. Links
  and devices cannot be copied.

## Security

- The connection is protected by SSH or TLS. copier refuses plain HTTP to another machine unless you
  pass `--allow-http`, for example inside a VPN.
- **The relay can read what you copy.** There is no end-to-end encryption, so run it on a machine
  that you trust.
- Each token opens all boards or the ones that you name. Tokens and the content of copies never go
  into process arguments or logs.
- Copies that a password manager marks as private are not shared.
- A copy can be pasted for a day. After that, a running relay or `copier sync`, or the next copier
  command, deletes its data. Names, sizes and notes stay in the history of the last 100 copies.

## How it works

```mermaid
flowchart TD
  L[laptop: copier sync] <--> R[relay: copier serve]
  W[workstation: copier sync] <--> R
  A[agent: copier copy / paste] <--> R
```

A copy is a small list of names, types and sizes: an offer. The relay gives it the next revision number
and tells everybody who waits. The bytes follow apart from it, and only to machines that read them.

- **Nothing polls.** The desktop reports each new copy, and the relay answers a waiting request when
  one arrives.
- **The newest copy wins.** The other one stays in the history.
- **Wayland** desktops need the `ext-data-control` protocol, which labwc and other desktops on a recent
  wlroots have. On the others, such as GNOME, copier uses X11 through Xwayland.
  `wayland-info | grep ext_data_control` tells you which one you have.

Measured on a laptop (i7-1355U), with relay and clients on the same machine:

| | |
|---|---|
| Copy text on one desktop until another one can paste it | 0.12 s |
| `copier copy` / `copier paste` of 300 KB | 13 ms / 4 ms |
| 64 MiB of files to another machine | 0.46 s |
| `copier sync` when nothing happens | under 0.1% of one core, 12 MiB |
| Relay | 10 MiB |

## Develop

```sh
make check   # format, lint, all tests: also on a hidden Wayland and X11 desktop
make help    # the other targets
```

## License

[MIT](LICENSE)
