# Security

What protects a copy, who can read it, and how long it stays.

> [!IMPORTANT]
> The relay can read what you copy. There is no end-to-end encryption. Run it on a machine that you
> trust.

## The connection

- Use an SSH tunnel or TLS. A client refuses plain HTTP to another machine unless you pass
  `--allow-http`, for example inside a VPN. `copier join` saves that choice.
- The relay refuses to listen on another address than loopback without a certificate, unless you pass
  `--allow-http`.
- A client does not follow redirects.

## Tokens

- Each token opens all boards, or the ones that its line names. A token that opens a board can read
  it and copy to it. There are no read-only tokens.
- `copier join` saves the token in `config.json`, which only your user can read.
- copier takes a token from a file or from `COPIER_TOKEN`, not as an argument. It does not write
  tokens or the content of copies to its logs.

## What sync shares

- Every new copy on the desktop goes to the board, unless it is marked private.
- Password managers that set `x-kde-passwordManagerHint` mark their copies that way. copier cannot
  tell that another copy is a secret.
- When you copy files in a file manager, the files are shared, and small ones are sent to the relay
  at once. Text that looks like a path is only text.
- `copier copy` and the stand-ins share what you give them. `--from-clipboard` shares a private copy
  too, because you ask for it.

## How long data stays

- A copy expires a day after it is made, or sooner. The relay then refuses its data, and deletes it
  within an hour.
- Other machines delete their data when it is a day old: `copier sync` looks each hour, and other
  copier commands look when they start. A machine that runs no copier keeps it.
- Files that you downloaded with `paste --files` are your files. copier does not delete them.
- The relay's history keeps names, sizes, notes and machine names of the last 100 copies of each
  board. These do not expire.

The relay does not encrypt its files. It makes them readable only for its user.

## Data from other machines

- copier checks names, sizes and types before it uses them. A file name cannot leave its folder.
- Received files keep their executable bit. Treat them like other downloads.
