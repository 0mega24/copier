# Give agents a clipboard

Agents on different machines can hand each other results without a desktop or a shared disk. Give
them their own board and token: they cannot see your desktop's board.

On each agent's machine, with the second token of the [quick start](quick-start.md) in a file:

```sh
copier join http://127.0.0.1:2587 --token-file agent-token --board agents
```

![vm-2 waits with copier paste --after 1. vm-1 copies a screenshot with a note. vm-2 gets it and lists the history.](demo/agents.gif)

## Leave a result

A copy of up to 32 MiB goes to the relay at once, so the agent can shut its machine down.

```sh
copier copy --note "login page renders" --file login.png
make test 2>&1 | copier copy --note "42 tests passed"
```

A note is one line of at most 500 bytes.

## Pick it up

```sh
copier history --json                # what is there: revision, type, size, note
copier paste --revision 7 > shot.png # one of the last 100 copies
copier paste --after 7 > shot.png    # wait until there is something newer than revision 7
```

The bytes of a copy are there for a day at most.

You can look at the agents' board from your desktop, with a token that opens it:

```sh
copier paste --board agents --local   # puts it on your clipboard
```

## Scripts that call xclip or wl-copy

copier has stand-ins for `xclip`, `wl-copy` and `wl-paste`. They use the shared clipboard, also on a
server without a desktop. In your shell, use aliases:

```sh
alias xclip='copier xclip' wl-copy='copier wl-copy' wl-paste='copier wl-paste'
```

A program does not see the aliases of a shell. For it, put a script with that name in your `PATH`:

```sh title="~/.local/bin/xclip"
#!/bin/sh
exec copier xclip "$@"
```

Make it executable. A symlink to copier does not work.

The stand-ins know only the [common options](commands.md#stand-ins) and refuse the others.
