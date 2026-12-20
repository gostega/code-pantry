#!/usr/bin/env bash
# dev-publish for code-pantry: serve a development build for testing.
#
# Until `serve` lands in M4, there is no long-running app to publish — so this
# exports the static index from the pantry and serves that directory. It is the
# honest thing to publish right now: the static index IS the M1
# surface, and it is the one that has to work when nothing else does.
set -euo pipefail

APP=code-pantry
MODE="${1:?usage: dev-publish.sh start|stop|backlog-start|backlog-stop <port>}"
PORT="${2:?port required}"
WORKDIR="$HOME/.local/share/dev-publish/$APP"
PIDFILE="$WORKDIR/$PORT.pid"
BASE="${CODE_PANTRY_DIR:-/mnt/data/code-pantry}"

mkdir -p "$WORKDIR"

host() { hostname | cut -d. -f1 | tr "[:upper:]" "[:lower:]"; }

expose() {
  if command -v tailscale >/dev/null 2>&1; then
    tailscale serve --bg --http="$PORT" "http://127.0.0.1:$PORT" >/dev/null 2>&1 || true
  fi
  echo "  http://$(host):$PORT"
}

stop_at() {
  if [[ -f $PIDFILE ]]; then
    kill "$(cat "$PIDFILE")" 2>/dev/null || true
    rm -f "$PIDFILE"
  fi
  command -v tailscale >/dev/null 2>&1 && tailscale serve --https="$PORT" off >/dev/null 2>&1 || true
  echo "stopped $APP on $PORT"
}

case "$MODE" in
  start)
    ./bin/$APP -base "$BASE" export >/dev/null 2>&1 || {
      echo "no pantry at $BASE yet — run: ./bin/$APP -base $BASE init" >&2
      exit 1
    }
    serve_dir="$BASE/manifests"
    stop_at >/dev/null 2>&1 || true
    ( cd "$serve_dir" && exec python3 -m http.server "$PORT" --bind 0.0.0.0 ) \
      >"$WORKDIR/$PORT.log" 2>&1 &
    echo $! > "$PIDFILE"
    sleep 0.4
    echo "code-pantry static index published from $serve_dir"
    expose
    echo "  (the served page is index.html — M4's \`serve\` replaces this with the live UI)"
    ;;
  stop) stop_at ;;
  backlog-start)
    export PATH="$HOME/.local/share/fnm/node-versions/v24.19.0/installation/bin:$PATH"
    stop_at >/dev/null 2>&1 || true
    backlog browser --port "$PORT" --no-open >"$WORKDIR/board-$PORT.log" 2>&1 &
    echo $! > "$PIDFILE"
    sleep 0.6
    echo "backlog board published"
    expose
    ;;
  backlog-stop) stop_at ;;
  *) echo "unknown mode: $MODE" >&2; exit 2 ;;
esac
