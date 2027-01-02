#!/bin/bash
# Lets the coordinator and the review engine work together in their real containers, with an invented GitHub and model:
# tests/coordinator.sh IMAGE ENGINE TEST, where TEST is from "go test -c ./cmd/clawdigger-coordinator"
# @relation(REV-903, REV-904, scope=file)
set -euo pipefail
image=$1
engine=$2
test=$(realpath "$3")
folder=$(mktemp -d)
name="engine-of-coordinator-$$"
trap 'docker rm -f "$name" "$name-checkers" >/dev/null 2>&1; rm -rf "$folder"' EXIT
mkdir "$folder/tests"
start() {  # start NAME FOLDER ARGUMENTS: as in compose.yml
    mkdir "$2"
    docker run --detach --name "$1" --user "$(id -u):$(id -g)" --network none --read-only --cap-drop ALL \
        --security-opt no-new-privileges --pids-limit 256 --memory 2g --tmpfs /tmp --volume "$2:/run/clawdigger" \
        --entrypoint clawdigger-sandbox "$engine" "${@:3}" >/dev/null
    for _ in $(seq 50); do [ -S "$2/checkers.sock" ] && break; sleep 0.1; done
}
start "$name" "$folder/engine" -stream -timeout 3h clawdigger-engine
start "$name-checkers" "$folder/checkers" clawdigger-checkers
(cd "$folder" && TMPDIR="$folder/tests" CLAWDIGGER_ENGINE="$folder/engine/checkers.sock" CLAWDIGGER_CHECKERS="$folder/checkers/checkers.sock" CLAWDIGGER_COORDINATOR="$image" \
    "$test" -test.run 'TestService$' -test.v)
for one in "$name" "$name-checkers"; do
    [ "$(docker inspect "$one" --format '{{.State.Running}}')" = true ] || { echo "FAILED: the container has ended"; docker logs "$one"; exit 1; }
    if docker logs "$one" 2>&1 | grep "a bug\|^panic"; then docker logs "$one"; exit 1; fi
done
