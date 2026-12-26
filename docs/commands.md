# Commands

All commands and their options. `copier COMMAND --help` prints them too.

| Command | Does |
|---|---|
| `copier serve` | Run the relay |
| `copier token` | Print a new random token |
| `copier join URL` | Save the relay, token and board of this machine |
| `copier sync` | Keep a desktop and the board the same |
| `copier copy [FILE...]` | Copy standard input, or files and folders |
| `copier paste` | Write the newest copy to standard output |
| `copier history` | List the last 100 copies: time, machine, type, size, note |

## Connection

All commands that talk to a relay take these. `copier join` saves them.

| Option | Variable | Meaning |
|---|---|---|
| `--url URL` | `COPIER_URL` | The relay |
| `--board NAME` | `COPIER_BOARD` | The board, `default` without one |
| `--token-file FILE` | `COPIER_TOKEN` (the token itself) | The token |
| `--allow-http` | | Plain HTTP to another machine, only on a trusted VPN |

`COPIER_DEVICE` sets the name of this machine in the history. Without it: the host name.

## copy

| Option | Meaning |
|---|---|
| `--file FILE` | Copy the content of the file, not the file |
| `--type TYPE` | MIME type of the content. Without it: found from the bytes |
| `--note LINE` | One line that says what this copy is |
| `--from-clipboard` | Copy what is on the desktop's clipboard, also when it is marked private |
| `--local` | Put it on this desktop's clipboard too |
| `--local-only` | Put it only on this desktop's clipboard, marked private |
| `--selection NAME` | `clipboard` (default) or `primary` |

## paste

| Option | Meaning |
|---|---|
| `--files DIR` | Download copied files to the new folder |
| `--type TYPE` | Write this format. Without it: the first of `--list-types` |
| `--list-types` | List the formats of the copy |
| `--revision N` | Paste an older copy |
| `--wait` | Wait for the next copy |
| `--after N` | Wait until there is a copy newer than revision `N` |
| `--local` | Put the copy on this desktop's clipboard |
| `--selection NAME` | `clipboard` (default) or `primary` |
| `--file-dir DIR` | Where files from other machines appear |

## history

`--json` prints one JSON list, oldest first.

## sync

| Option | Meaning |
|---|---|
| `--selection NAME` | `clipboard` (default) or `primary` |
| `--file-dir DIR` | Where files from other machines appear |

## serve

| Option | Default | Meaning |
|---|---|---|
| `--listen ADDRESS` | `127.0.0.1:2587` | Where to listen |
| `--token-file FILE` | `COPIER_TOKEN` | One `TOKEN [BOARD,BOARD...]` on each line |
| `--data FILE` | `~/.local/state/copier/relay.json` | The database. The copied data is in a folder next to it |
| `--tls-cert FILE`, `--tls-key FILE` | | Serve HTTPS |
| `--cache-quota BYTES` | 20 GiB | Most copied data on disk |

## Stand-ins

`copier xclip`, `copier wl-copy` and `copier wl-paste` take these options:

| Command | Options |
|---|---|
| `xclip` | `-i`, `-in`, `-o`, `-out`, `-t`, `-target`, `-selection`, `-sel`, one file |
| `wl-copy` | `-t`, `--type`, `-p`, `--primary`, the text as words |
| `wl-paste` | `-t`, `--type`, `-p`, `--primary`, `-l`, `--list-types`, `-n`, `--no-newline` |

They use the clipboard selection by default. Write a selection in full: `clipboard` or `primary`.

## Where copier keeps things

| Path | Holds |
|---|---|
| `~/.config/copier/config.json` | Relay, token and board, saved by `join` |
| `~/.local/state/copier/` | Copied data, received files, the relay's database, `background.log` |

`XDG_CONFIG_HOME` and `XDG_STATE_HOME` move them.

## Limits

| | |
|---|---|
| Text, pictures and other clipboard formats of one copy | 32 MiB, 128 formats |
| Files of one copy | 16 GiB, 4096 files and folders |
| History of a board | 100 copies |
| Boards of a relay | 32 |
| Board name | 1 to 64 letters, digits, `_` or `-` |
| Token | 16 characters or more |
| Note | 500 bytes, one line |
