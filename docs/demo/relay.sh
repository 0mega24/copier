# Sourced by the demos: a relay with one token for desktops and one for agents, all under $D.
D=$(mktemp -d /tmp/copier-demo.XXXX)
# Both demos can run at the same time.
PORT=$((20000 + RANDOM % 10000))
DESKTOP=$(copier token) AGENT=$(copier token)
printf '%s\n%s agents\n' "$DESKTOP" "$AGENT" >"$D/tokens"
copier serve --listen "127.0.0.1:$PORT" --data "$D/relay.json" --token-file "$D/tokens" 2>/dev/null &
echo $! >"$D/relay.pid"

# on NAME TOKEN BOARD COMMAND... runs a command as another machine.
on() {
  local name=$1 token=$2 board=$3
  shift 3
  mkdir -p "$D/$name/run" && chmod 700 "$D/$name/run"
  env HOME="$D/$name" XDG_STATE_HOME="$D/$name/state" XDG_CONFIG_HOME="$D/$name/config" \
    COPIER_DEVICE="$name" COPIER_URL="http://127.0.0.1:$PORT" COPIER_TOKEN="$token" COPIER_BOARD="$board" "$@"
}
