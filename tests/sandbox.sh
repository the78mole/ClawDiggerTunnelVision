#!/bin/bash
# Checks in a real container that a hostile job leaves nothing behind: tests/sandbox.sh IMAGE
# @relation(REV-019, REV-108, scope=file)
set -euo pipefail
image=$1
folder=$(mktemp -d)
name="sandbox-test-$$"
trap 'docker rm -f "$name" >/dev/null 2>&1; rm -rf "$folder"' EXIT

start() {  # the job is a shell script here, so that the test can do what a taken over analyser could do
    docker run --detach --name "$name" --user "$(id -u):$(id -g)" --network none --read-only --cap-drop ALL \
        --security-opt no-new-privileges --pids-limit 256 --memory 2g --tmpfs /tmp --volume "$folder:/run/clawdigger" \
        --entrypoint clawdigger-sandbox "$image" "$@" >/dev/null
    for _ in $(seq 50); do [ -S "$folder/checkers.sock" ] && return; sleep 0.1; done
    docker logs "$name"; exit 1
}

job() {
    python3 - "$folder/checkers.sock" "$1" <<'PYTHON'
import socket, sys
with socket.socket(socket.AF_UNIX) as s:
    s.settimeout(40); s.connect(sys.argv[1]); s.sendall(sys.argv[2].encode()); s.shutdown(socket.SHUT_WR)
    while part := s.recv(65536): sys.stdout.write(part.decode())
PYTHON
}

expect() {
    if [ "$2" != "$3" ]; then echo "FAILED: $1: $2 instead of $3"; docker logs "$name" | tail -5; exit 1; fi
    echo "ok: $1"
}

look='ps=0; for p in /proc/[0-9]*; do [ "$p" = /proc/1 ] || [ "$p" = "/proc/$$" ] || ps=$((ps+1)); done
    printf "[%d, %d]" "$ps" "$(ls -A /tmp /dev/shm /dev/mqueue /run/clawdigger | grep -vc ":$\|^$\|^checkers.sock$")"'

start sh
# A process that leaves its parent and session, files in all folders, one of them without rights.
expect "hostile job" "$(job 'setsid sh -c "trap \"\" TERM HUP; while :; do echo x >/tmp/again; sleep 0.01; done" >/dev/null 2>&1 &
    echo x >/dev/shm/x; echo x >/run/clawdigger/x; mkdir -p /tmp/a/b; echo x >/tmp/a/b/c; ln -s /run/clawdigger /tmp/link; chmod 000 /tmp/a/b /tmp/a; echo 1')" 1
expect "nothing is left of it" "$(job "$look")" "[0, 0]"
# shellcheck disable=SC2016
expect "a process that keeps the output open does not hold up the queue" "$(job 'sleep 1000 & echo 2')" 2
expect "nothing is left of it either" "$(job "$look")" "[0, 0]"
expect "many processes" "$(job 'i=0; while [ $i -lt 100 ]; do (setsid sleep 1000 >/dev/null 2>&1 &); i=$((i+1)); done; echo 3')" 3
expect "all of them are gone" "$(job "$look")" "[0, 0]"
# The program that cleans up runs as the same user.
expect "its memory and open files are closed to a job" \
    "$(job 'cat /proc/1/environ >/dev/null 2>&1 && echo 4 || { ls /proc/1/fd >/dev/null 2>&1 && echo 5 || echo 6; }')" 6
expect "it cannot be killed" "$(job 'kill -9 1; kill -STOP 1; echo 7')" 7
expect "and goes on" "$(job 'echo 8')" 8
expect "other writable places" "$(job 'find / -xdev -writable -not -type l -not -path "/proc/*" 2>/dev/null | grep -vc "^/tmp\|^/dev\|^/run/clawdigger" || true')" 0
expect "an answer that is no JSON" "$(job 'echo x')" '{"error":"the analyser gave no usable answer"}'
expect "a failed job" "$(job 'exit 3')" '{"error":"exit status 3"}'
# A socket in the place of the real one would get the files of the next job. Then the container ends.
job 'rm /run/clawdigger/checkers.sock; touch /run/clawdigger/checkers.sock; echo 9' >/dev/null
sleep 0.5
expect "a replaced socket ends the container" "$(docker inspect "$name" --format '{{.State.Running}}')" false
# Its folder is a volume, so the damage is still there at the next start.
again() {
    docker start "$name" >/dev/null
    for _ in $(seq 30); do [ -S "$folder/checkers.sock" ] && break; sleep 0.1; done
    expect "$1" "$(job 'echo 10')" 10
}
again "it works again after that"
job 'cd /run/clawdigger && rm checkers.sock && mkdir -p checkers.sock/x && chmod 000 checkers.sock; echo 11' >/dev/null
sleep 0.5
again "and after a folder in the place of the socket"
job 'chmod 000 /run/clawdigger; echo 12' >/dev/null
sleep 0.5
again "and after the rights to its folder were taken away"
docker rm --force "$name" >/dev/null

start -stream sh  # the connection itself is the input and output of the job
expect "hostile job with the whole connection" "$(job 'setsid sh -c "trap \"\" TERM HUP; while :; do echo x >/tmp/again; sleep 0.01; done" >/dev/null 2>&1 &
    (sleep 1000 &); echo x >/dev/shm/x; echo 1')" 1
expect "nothing is left of it either" "$(job "$look")" "[0, 0]"
python3 - "$folder/checkers.sock" <<'PYTHON'
import socket, sys
with socket.socket(socket.AF_UNIX) as s:
    s.connect(sys.argv[1]); s.sendall(b'echo; trap "" TERM HUP PIPE; while :; do sleep 1; done\n'); s.recv(1)
PYTHON
expect "a job ends with its connection, also if it does not want to" "$(job "$look")" "[0, 0]"
docker rm --force "$name" >/dev/null

start clawdigger-checkers
expect "a real analyser" "$(job '{"number": 0, "files": {"a.py": "aW1wb3J0IG9zCg=="}}' | grep -c '"rows".*F401')" 1
expect "a path to another folder" "$(job '{"number": 0, "files": {"../a.py": ""}}' | grep -c 'unsafe path')" 1

if docker run --rm --entrypoint clawdigger-sandbox --init "$image" sh 2>/dev/null; then echo "FAILED: runs although it is not the first process"; exit 1; fi
echo "ok: refuses to run anywhere else"
