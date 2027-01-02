#!/bin/bash
# Creates a GitHub App in an invented GitHub, with the real program in its container: tests/setup.sh IMAGE
# @relation(REV-019, scope=file)
set -euo pipefail
image=$1
folder=$(mktemp -d)
name="setup-test-$$"
server=
trap 'docker rm -f "$name" >/dev/null 2>&1; [ -z "$server" ] || kill "$server" 2>/dev/null; rm -rf "$folder"' EXIT
mkdir "$folder/secrets"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$folder/tls.key" -out "$folder/tls.crt" -days 2 -subj /CN=127.0.0.1 \
    -addext subjectAltName=IP:127.0.0.1 2>/dev/null
openssl genrsa -out "$folder/app.pem" 2048 2>/dev/null

cat > "$folder/github.py" <<'PYTHON'
import http.server, json, pathlib, ssl, sys
folder = pathlib.Path(sys.argv[1])
RIGHTS = {"checks": "write", "contents": "read", "issues": "write", "metadata": "read", "pull_requests": "write", "statuses": "read"}
class Handler(http.server.BaseHTTPRequestHandler):
    def answer(self, body, status=200):
        data = json.dumps(body).encode()
        self.send_response(status); self.send_header("Content-Length", str(len(data))); self.end_headers(); self.wfile.write(data)
    def do_GET(self): self.answer({"type": "User"} if self.path == "/api/v3/users/mole" else {}, 200)
    def do_POST(self):
        assert self.path == "/api/v3/app-manifests/c0de/conversions", self.path
        self.answer({"id": 4711, "slug": "digger", "pem": (folder / "app.pem").read_text(), "permissions": RIGHTS}, 201)
    def log_message(self, *_): pass
server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); context.load_cert_chain(folder / "tls.crt", folder / "tls.key")
server.socket = context.wrap_socket(server.socket, server_side=True)
(folder / "port").write_text(str(server.server_port))
server.serve_forever()
PYTHON
timeout 60 python3 "$folder/github.py" "$folder" &
server=$!
for _ in $(seq 50); do [ -s "$folder/port" ] && break; sleep 0.1; done
here=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
form="http://127.0.0.1:$here"

timeout 50 docker run --rm --init --name "$name" --network host --user "$(id -u):$(id -g)" --read-only --cap-drop ALL \
    --security-opt no-new-privileges --env SSL_CERT_FILE=/tls.crt --volume "$folder/tls.crt:/tls.crt:ro" \
    --volume "$folder/secrets:/secrets" "$image" -address "127.0.0.1:$here" -self "$form" \
    -url "https://127.0.0.1:$(cat "$folder/port")" -owner mole >"$folder/out" 2>"$folder/log" &
program=$!

expect() {
    if [ "$2" != "$3" ]; then echo "FAILED: $1: $2 instead of $3"; cat "$folder/log"; exit 1; fi
    echo "ok: $1"
}

page=$(curl --silent --show-error --retry 20 --retry-delay 1 --retry-connrefused "$form/")
state=$(grep -oE 'state=[A-Z0-9]+' <<< "$page" | head -n 1)
expect "the form shows the rights" "$(grep -c '<li>contents: read</li>' <<< "$page")" 1
status() { curl --silent --output /dev/null --write-out "$1" "${@:2}"; }
expect "an answer that nobody asked for" "$(status '%{http_code}' "$form/created?code=c0de&state=x")" 403
expect "another name for this computer" "$(status '%{http_code}' --header 'Host: evil.example.com' "$form/")" 403
expect "GitHub leads to the installation" "$(status '%{http_code} %{redirect_url}' "$form/created?code=c0de&$state")" \
    "303 https://127.0.0.1:$(cat "$folder/port")/apps/digger/installations/new"
wait "$program"
expect "the script gets ID and name" "$(cat "$folder/out")" "4711 digger"
expect "the key is only in its file" "$(cat "$folder/out" "$folder/log" | grep -c 'PRIVATE KEY' || true)" 0
expect "only the owner can read it" "$(stat --format %a "$folder/secrets/github-app.pem")" 400
cmp "$folder/app.pem" "$folder/secrets/github-app.pem" && echo "ok: it is the right key"
expect "nothing else is left" "$(ls -A "$folder/secrets")" github-app.pem
