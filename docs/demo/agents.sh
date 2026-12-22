# Run by agents.tape: two agents on two machines, one tmux pane each.
source docs/demo/relay.sh
trap 'tmux -L copier-demo kill-server; kill "$(cat "$D/relay.pid")"; rm -rf "$D"' EXIT HUP TERM
magick -size 640x360 gradient:'#516d84-#1e2021' -fill white -pointsize 40 -gravity center -annotate 0 'Login works' "$D/login.png"
echo hello | on vm-1 "$AGENT" agents copier copy 2>/dev/null
for vm in vm-1 vm-2; do
  mkdir -p "$D/$vm"
  printf "PS1='\\[\\e[1;33m\\]%s\\[\\e[0m\\] $ '\ncd\nclear\n" $vm >"$D/$vm/.bashrc"
done
cp "$D/login.png" "$D/vm-1/login.png"
shell() { echo "$(declare -p D PORT AGENT); $(declare -f on); on $1 \"\$AGENT\" agents bash --rcfile \"\$D/$1/.bashrc\" -i"; }
tmux -L copier-demo -f /dev/null new-session -d "bash -c '$(shell vm-1)'" \; \
  set -g status off \; set -g pane-border-style fg='#425c72' \; set -g pane-active-border-style fg='#d97752' \; \
  split-window -v "bash -c '$(shell vm-2)'" \; select-pane -t 1 \; attach
