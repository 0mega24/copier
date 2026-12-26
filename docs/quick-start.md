# Quick start

Share one clipboard between two desktops. One machine that is always on runs the relay. The others
connect to it.

## 1. The relay

Make one token for your desktops and one for your agents. The word after a token limits it to that
board. A token without a word opens all boards.

```sh
mkdir -p ~/.config/copier
(umask 077; echo "$(copier token)"; echo "$(copier token) agents") > ~/.config/copier/tokens
copier serve --token-file ~/.config/copier/tokens
```

## 2. The connection

The relay listens on `127.0.0.1:2587`. An SSH tunnel on each desktop is enough to reach it:

```sh
ssh -N -L 2587:127.0.0.1:2587 server
```

Or give the relay a certificate, with `--listen :2587 --tls-cert cert.pem --tls-key key.pem`. The
desktops then join its `https://` address.

## 3. The desktops

Put the first token in a file on each one, here `token`. Then:

```sh
copier join http://127.0.0.1:2587 --token-file token
copier sync   # add this to the autostart of your desktop
```

Now copy and paste as always. Text, pictures, HTML, files and formats of single programs all travel.
What is on the clipboard when `sync` starts for the first time stays on that machine.

## Keep the relay running

A systemd user unit for the relay. The path is the one of `make install`; change it if your copier is
somewhere else (`command -v copier`).

```ini title="~/.config/systemd/user/copier.service"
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

The relay reads the token file when it starts. Restart it after a change.
