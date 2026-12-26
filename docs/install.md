# Install

Put copier on each machine that shares the clipboard, also on the one that runs the relay. It is one
binary for Linux.

```sh
nix profile install github:0mega24/copier       # Nix
go install github.com/0mega24/copier@latest     # Go 1.27
```

Use the same version on all machines. The protocol can still change.

## From source

This needs Nix with flakes. The build runs in the dev shell.

```sh
git clone https://github.com/0mega24/copier && cd copier
make install   # to ~/.local/bin
```

## Files on a desktop

To paste files from another machine on a desktop, copier mounts them. That needs `/dev/fuse` and the
system's `fusermount3`, which most distributions have (package `fuse3`). Without them,
`copier paste --files DIR` still downloads the files.

Next: the [quick start](quick-start.md).
