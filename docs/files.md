# Copy files and folders

Copy files in your file manager while `copier sync` runs, or from a shell:

```sh
copier copy report.pdf photos/
```

## Paste them

On another desktop with `copier sync`, they appear as normal files in a read-only folder. A file
downloads when a program reads it, in parts of 1 MiB, so a program that reads only the end of a large
file does not download all of it.

Without a desktop, download them into a folder. The folder must not exist yet.

```sh
copier paste --files ./received
```

## Small and large copies

- A copy of up to 32 MiB and 256 files and folders goes to the relay at once. Its machine can go
  offline.
- A larger one stays on its machine, which sends the parts that somebody reads. copier starts a
  background process for that. Keep the machine on. After a restart, copy again.
- When a file of a large copy changes before its part is sent, reading it fails. You never get half
  of one version and half of another.

## Limits

- A copy has at most 16 GiB and 4096 files and folders.
- It keeps names, folders and the executable bit. Links and devices cannot be copied.
- A copy can be pasted for a day at most.
- The relay keeps at most 20 GiB of copied data. `--cache-quota` changes that.

Next: [who can read a copy](security.md).
