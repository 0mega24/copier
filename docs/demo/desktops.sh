#!/usr/bin/env bash
# Records docs/demo/desktops.gif: two shale desktops, headless, each with its own runtime directory.
# They never touch the live session. SHALE is the compositor to run.
set -euo pipefail
unset DISPLAY WAYLAND_DISPLAY
source docs/demo/relay.sh
SHALE=${SHALE:-shale}
declare -A displays
pids=("$(cat "$D/relay.pid")")
trap 'kill "${pids[@]}" 2>/dev/null || true; wait 2>/dev/null || true; rm -rf "$D"' EXIT

desktop() { on "$1" "$DESKTOP" default env XDG_RUNTIME_DIR="$D/$1/run" "${@:2}"; }
# spawn MACHINE COMMAND... runs in the background. pid is the command itself, not a wrapper shell.
spawn() {
  local file
  file=$(mktemp "$D/pid.XXXX")
  desktop "$1" bash -c 'echo $$ >"$0"; exec "$@"' "$file" "${@:2}" &
  until [[ -s $file ]]; do sleep 0.05; done
  pid=$(<"$file")
  pids+=("$pid")
}
start() {
  spawn "$1" env WLR_BACKENDS=headless WLR_RENDERER=gles2 WLR_LIBINPUT_NO_DEVICES=1 "$SHALE" >"$D/$1.log" 2>&1
  for _ in $(seq 100); do
    display=$(find "$D/$1/run" -name 'wayland-?' -printf '%f')
    [[ -n $display ]] && break
    sleep 0.1
  done
  displays[$1]=$display
  eval "$1() { desktop $1 env WAYLAND_DISPLAY=$display \"\$@\"; }"
  printf 'PS1="\\[\\e[1;33m\\]%s\\[\\e[0m\\] $ "\ncd\nclear\n' "$1" >"$D/$1/.bashrc"
  spawn "$1" env WAYLAND_DISPLAY="$display" copier sync 2>/dev/null
  spawn "$1" env WAYLAND_DISPLAY="$display" foot --font='0xProto Nerd Font Mono:size=24' \
    --override=colors-dark.background=1e2021 --override=colors-dark.foreground=e4dfe9 \
    bash --rcfile "$D/$1/.bashrc" -i 2>/dev/null
}
# say MACHINE TEXT types TEXT and Enter into the focused window. The first pause is needed: the
# window drops keys until it has the keymap of the new virtual keyboard.
say() { "$1" wtype -s 400 -d 45 "$2" -s 400 -k Return; }

start laptop
start workstation
sleep 2.5
# --no-damage: without it a still screen adds no frames and the two videos differ in length.
recorders=()
for m in laptop workstation; do
  spawn $m env WAYLAND_DISPLAY="${displays[$m]}" wf-recorder --no-damage -y -r 20 -f "$D/$m.mkv" >/dev/null 2>&1
  recorders+=("$pid")
done
sleep 1
say laptop "date; echo 42 tests passed"
sleep 1
say laptop "grim - | wl-copy"
sleep 2.5
say workstation "wl-paste | swayimg -"
sleep 4
# wf-recorder writes the end of its file on SIGINT.
kill -INT "${recorders[@]}"
sleep 1.5
ffmpeg -v error -y -i "$D/laptop.mkv" -i "$D/workstation.mkv" -filter_complex \
  "[0]pad=iw+24:ih:0:0:color=0x425c72[a];[a][1]hstack=shortest=1,fps=12,scale=1200:-1:flags=lanczos,split[x][y];[x]palettegen=max_colors=96[p];[y][p]paletteuse=dither=none" \
  docs/demo/desktops.gif
