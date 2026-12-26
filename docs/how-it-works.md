# How it works

One relay, any number of clients, and a board for each group that shares a clipboard.

```mermaid
flowchart TD
  L[laptop: copier sync] <--> R[relay: copier serve]
  W[workstation: copier sync] <--> R
  A[agent: copier copy / paste] <--> R
```

A copy is a small list of names, types and sizes: an offer. The relay gives it the next revision
number and tells everybody who waits. The bytes travel apart from it.

- **No delay from polling.** The desktop reports each new copy, and the relay answers a waiting
  request when a copy arrives.
- **The newest copy wins.** The others stay in the history.
- **Files download when they are read.** See [files and folders](files.md).

## Wayland and X11

On Wayland, copier uses the `ext-data-control` protocol. A desktop without it, such as GNOME, needs
Xwayland: copier then uses X11. `wayland-info | grep ext_data_control` shows if your desktop has it.
