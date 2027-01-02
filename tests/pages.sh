#!/bin/bash
# Checks that web page and API start in their real containers, and let nobody in without a sign-in or a token, even though
# there is no coordinator: tests/pages.sh WEB API
# @relation(REV-057, REV-095, scope=file)
set -euo pipefail
web=$1
api=$2
folder=$(mktemp -d)
names=("web-$$" "api-$$")
trap 'docker rm -f "${names[@]}" >/dev/null 2>&1; rm -rf "$folder"' EXIT
hash=$(printf 'a long password\na long password\n' | docker run --rm --interactive --network none "$web" password | grep -o 'v1:[^ ]*')
cat > "$folder/clawdigger.yml" <<YML
github: {app_id: 1, private_key_file: /nothing}
repositories: [a/b]
web: {sign_in: {password: {name: somebody, hash: "$hash"}}}
YML
chmod 755 "$folder" && chmod 644 "$folder/clawdigger.yml"
run=(docker run --detach --read-only --cap-drop ALL --security-opt no-new-privileges --volume "$folder/clawdigger.yml:/etc/clawdigger/clawdigger.yml:ro")
"${run[@]}" --name "${names[0]}" --publish 127.0.0.1::8080 "$web" -address 0.0.0.0 >/dev/null
"${run[@]}" --name "${names[1]}" --publish 127.0.0.1::8082 "$api" -address 0.0.0.0 >/dev/null
pages=http://$(docker port "${names[0]}" 8080)
programs=http://$(docker port "${names[1]}" 8082)
expect() { # status address [more for curl]
    local status
    status=$(curl --silent --retry 15 --retry-delay 1 --retry-all-errors --output "$folder/body" --write-out '%{http_code}' "${@:3}" "$2" || true)
    [ "$status" = "$1" ] || { echo "FAILED: $2 answers $status instead of $1"; cat "$folder/body"; docker logs "${names[0]}"; docker logs "${names[1]}"; exit 1; }
}
expect 303 "$pages/"
expect 200 "$pages/sign-in"
expect 403 "$pages/sign-in" --header "Host: somebody.example"
expect 200 "$programs/api/v1/openapi.json"
expect 200 "$programs/api/v1/docs"
expect 200 "$programs/api/v1/docs/swagger-ui-bundle.js"
expect 401 "$programs/api/v1/status"
expect 401 "$programs/mcp" --request POST --data '{}'
echo "ok: web page and API start, and let nobody in"
