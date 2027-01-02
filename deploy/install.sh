#!/bin/bash
# Installs ClawDigger from this checkout: builds the images, creates the GitHub App with the rights that it needs,
# asks for the other key and starts everything. docs/how-it-works.md explains it.
#
#   deploy/install.sh          install, or build again and restart after a change
#   deploy/install.sh keys     enter another API key for Claude
#   deploy/install.sh app      create the GitHub App again, or use another one
#   deploy/install.sh limits   change the limits for the cost
#   deploy/install.sh accounts let it work for other accounts, too, such as an organisation
#   deploy/install.sh check    check the keys and the repositories, costs nothing
#
# The keys only go into deploy/secrets, which git ignores and only the user of the containers can read.
# It also has to work with Bash 3.2 and the tools of macOS. The scripts in single quotes run in a container.
# shellcheck disable=SC2016
set -euo pipefail
cd "$(dirname "$0")"
umask 077
image=ghcr.io/the78mole/clawdiggertunnelvision-coordinator:local  # has a shell
web_image=ghcr.io/the78mole/clawdiggertunnelvision-web:local
setup_image=ghcr.io/the78mole/clawdiggertunnelvision-setup:local
setup_port=${CLAWDIGGER_SETUP_PORT:-8090}

fail() { echo "error: $*" >&2; exit 1; }

ask() {  # ask VARIABLE QUESTION PATTERN
    local answer
    while true; do
        read -rp "$2 " answer || fail "no answer"
        if [[ $answer =~ ^($3)$ ]]; then printf -v "$1" %s "$answer"; return; fi
        echo "  This does not fit."
    done
}

ask_hidden() {
    local answer
    read -rsp "$2 " answer || fail "no answer"
    echo
    printf -v "$1" %s "$answer"
}

as_root() {  # as_root SCRIPT [ARGUMENT...]: in the folder with the keys, which only the user of the containers can read
    docker run --rm --interactive --user 0 --network none --volume "$PWD/secrets:/secrets" --entrypoint sh "$image" \
        -c "$1" sh "${@:2}"
}

keep() {  # keep NAME: writes the input to a file that only the containers can read, without sudo
    as_root 'umask 077 && cat > "/secrets/$1" && chown 10001:10001 /secrets "/secrets/$1" && chmod 500 /secrets && chmod 400 "/secrets/$1"' "$1"
}

has() { as_root 'test -s "/secrets/$1"' "$1" < /dev/null; }

ask_key() {
    local key
    ask_hidden key "API key for Claude, from https://platform.claude.com/settings/keys (is not shown):"
    [ -n "$key" ] || fail "the API key is empty"
    printf '%s\n' "$key" | keep anthropic-api-key
}

# The repositories stand in the settings, which have only names that were checked.
repositories() { sed -n 's/^repositories: \[\(.*\)\]$/\1/p' clawdigger.yml | tr -d ' ' | tr , '\n'; }

kept_accounts() { sed -n 's/^github: {.*\(, accounts: \[[^]]*\]\).*}$/\1/p' clawdigger.yml; }

set_app() {  # set_app ID ACCOUNTS
    set_line github "github: {app_id: $1, private_key_file: /run/secrets/github-app.pem$(kept github url)$2}"
}

ask_accounts() {  # ask_accounts VARIABLE: as a part of the line for the app
    local names
    echo
    echo "ClawDigger works for the owners of the repositories above. Should it also work for other accounts, such as your"
    echo "organisations? You then activate their repositories on the web page."
    ask names "Names with spaces between them, or only Enter for none:" "([A-Za-z0-9-]+( +[A-Za-z0-9-]+)*)?"
    # shellcheck disable=SC2001
    [ -z "$names" ] || names=", accounts: ['$(sed "s/  */', '/g" <<< "$names")']"
    printf -v "$1" %s "$names"
}

create_app() {
    local owners owner choices how rights=() id slug pem found accounts
    owners=$(repositories | cut -d/ -f1 | tr '[:upper:]' '[:lower:]' | sort -u)
    accounts=$(kept_accounts)
    [ -n "$accounts" ] || ask_accounts accounts
    echo
    echo "ClawDigger needs a GitHub App of your own. This script creates it with the right permissions."
    echo "You need a browser on this computer. Otherwise use an app that you have created yourself."
    ask how "Create the app now, or use an existing one? (new/existing)" "new|existing"
    if [ "$how" = existing ]; then
        ask id "App ID (a number, at the top of the page of the app):" "[1-9][0-9]{0,11}"
        ask pem "Path of its private key (.pem):" ".+"
        pem=${pem/#\~/$HOME}
        grep -q "PRIVATE KEY" "$pem" || fail "$pem is no private key"
        keep github-app.pem < "$pem"
        set_app "$id" "$accounts"
        echo "The key is in deploy/secrets. You can delete $pem."
        return
    fi
    owner=$owners
    if [ "$(wc -l <<< "$owners")" -gt 1 ]; then
        choices=$(paste -s -d '|' - <<< "$owners")
        ask owner "Which account should own the app? (${choices//|//})" "$choices"
    fi
    if [ "$owner" != "$owners" ] || [ -n "$accounts" ]; then
        echo "The app will be public, because GitHub does not let other accounts install it otherwise. Strangers can install it,"
        echo "too, but ClawDigger does nothing for them."
        rights+=(-public)
    fi
    echo "May ClawDigger also close its conversations once a finding is fixed? GitHub only allows this to apps"
    ask found "that may write code. Without it, you close them yourself. (y/n)" "[yn]"
    [ "$found" = n ] || rights+=(-close)
    as_root 'chown 10001:10001 /secrets && chmod 700 /secrets' < /dev/null
    echo
    echo "Open this address in your browser, and follow the steps there:"
    echo
    echo "    http://127.0.0.1:$setup_port"
    echo
    echo "At the end, GitHub asks where to install the app. Choose \"Only select repositories\" and there:"
    repositories | sed 's/^/    /'
    found=$(docker run --rm --init --read-only --cap-drop ALL --security-opt no-new-privileges \
        --publish "127.0.0.1:$setup_port:8090" --volume "$PWD/secrets:/secrets" "$setup_image" \
        -address 0.0.0.0:8090 -self "http://127.0.0.1:$setup_port" -owner "$owner" ${rights[@]+"${rights[@]}"} < /dev/null) \
        || fail "the app was not created"
    as_root 'chmod 500 /secrets' < /dev/null
    read -r id slug <<< "$found"
    [[ $id =~ ^[0-9]+$ ]] || fail "the app was not created"
    set_app "$id" "$accounts"
    echo
    echo "The app $slug exists, and its key is in deploy/secrets."
    installing="https://github.com/apps/$slug/installations/new"
}

ask_limits() {  # ask_limits VARIABLE
    local entered hard number="([1-9][0-9]{0,5}(\.[0-9]+)?|0\.[0-9]*[1-9][0-9]*)"  # "entered" must not be the name VARIABLE
    echo
    echo "How many dollars may reviews cost at most? A review of a medium change costs about 1 to 2 dollars."
    ask entered "Limits for 5 hours, a week and a month, for example 6 23 100:" "$number +$number +$number"
    echo "Soft limits let a review that has begun finish, and \"review force\" goes beyond them. Nothing exceeds a hard one:"
    echo "a running review then stops, and goes on when there is room again."
    ask hard "Which ones are hard? (none, all, or names: five_hours week month)" \
        "none|all|(five_hours|week|month)( +(five_hours|week|month))*"
    case $hard in
        none) hard= ;;
        all) hard="five_hours week month" ;;
    esac
    # shellcheck disable=SC2001,SC2086  # the amounts go into words on purpose
    printf -v "$1" 'limits: {five_hours: %s, week: %s, month: %s, hard: [%s]%s}' $entered "$(sed 's/  */, /g' <<< "$hard")" "$(kept limits month_starts_on)"
}

kept() {  # kept KEY NAME: a setting of this line that the script does not ask for, with a comma before it
    [ ! -e clawdigger.yml ] || sed -n "s/^$1: \(.*[{ ]\)\($2: [^,}]*\).*}\$/, \2/p" clawdigger.yml
}

set_line() {  # set_line KEY LINE: replaces the line of the settings that begins with KEY
    local changed
    grep -q "^$1: {.*}\$" clawdigger.yml || fail "enter this into deploy/clawdigger.yml yourself: $2"
    # Not "sed -i", which works in another way on macOS. The file keeps its rights, so the containers can still read it.
    changed=$(awk -v key="$1: " -v line="$2" 'index($0, key) == 1 { $0 = line } { print }' clawdigger.yml)
    printf '%s\n' "$changed" > clawdigger.yml
}

ask_settings() {
    local repositories list publish password hash amounts
    echo
    ask repositories "Repositories, as owner/name with spaces between them:" \
        "[A-Za-z0-9-]+/[A-Za-z0-9._-]+( +[A-Za-z0-9-]+/[A-Za-z0-9._-]+)*"
    ask publish "Write reviews into the pull requests? Otherwise they only stand on the web page. (y/n)" "[yn]"
    ask_limits amounts
    while true; do
        ask_hidden password "Password for the web page, at least 12 characters (is not shown):"
        # In a pipe, so that no other user of this computer sees it.
        hash=$(printf '%s\n%s\n' "$password" "$password" \
            | docker run --rm --interactive --network none "$web_image" password 2>/dev/null) && break
        echo "  This does not fit."
    done
    # shellcheck disable=SC2001
    list="[$(sed 's/  */, /g' <<< "$repositories")]"
    {
        echo "# All settings: clawdigger.example.yml"
        echo "github: {app_id: 0, private_key_file: /run/secrets/github-app.pem}"
        echo "anthropic: {api_key_file: /run/secrets/anthropic-api-key}"
        echo "repositories: $list"
        [ "$publish" = n ] || echo "publish: $list"
        echo "# Dollars. Also set a limit for the key in the Claude Console."
        echo "$amounts"
        echo "web: {sign_in: {password: {name: admin, hash: '$hash'}}}"
    } > clawdigger.yml.new
    chmod 644 clawdigger.yml.new  # the containers read it as another user
    mv clawdigger.yml.new clawdigger.yml  # so that an interrupted installation leaves no half of it
}

check() { docker compose exec -T service /program check "$@"; }  # with -quiet only whether the app may read the repositories

wait_for_app() {  # only after the app was created here
    [ -n "$installing" ] || return 0
    echo "Waiting until the app is installed. The page for it is also here: $installing"
    for _ in $(seq 120); do
        ! check -quiet 2>/dev/null || return 0
        sleep 5
    done
    echo "The app is not installed yet. Do it later, and then run: deploy/install.sh check"
}

start() {
    # First the service, or it would lose its engines in the middle of a review.
    docker compose stop service 2>/dev/null || true
    # Always new containers, because Compose does not notice other keys or settings. Reviews go on where they stopped.
    docker compose up --detach --remove-orphans --force-recreate
    # The broker only answers for repositories once the service has begun to work. An installation that is updated takes
    # its earlier reviews over before that.
    for _ in $(seq 20); do
        ! check -quiet >/dev/null 2>&1 || break
        sleep 1
    done
    wait_for_app
    echo
    if ! check; then
        echo
        echo "Something does not work yet, see above. The settings are in deploy/clawdigger.yml. Check again: deploy/install.sh check"
        exit 1
    fi
    echo
    echo "ClawDigger runs. Web page: http://$(docker compose port web 8080), name: admin"
    echo "Log: cd deploy && docker compose logs -f service"
}

docker compose version >/dev/null || fail "Docker with Compose is needed"
if [ ! -e .env ]; then
    {
        echo "COMPOSE_FILE=compose.yml:compose.build.yml"
        echo "COMPOSE_PROFILES=web"
        echo "CLAWDIGGER_VERSION=local"
        echo "CLAWDIGGER_WEB_PORT=${CLAWDIGGER_WEB_PORT:-8080}"
    } > .env
elif ! grep -q "^CLAWDIGGER_VERSION=local$" .env; then
    fail "deploy/.env belongs to another installation"
fi

installing=
case ${1:-install} in
    install)
        # Both folders have to exist, or Docker creates them for root.
        mkdir -p secrets web-secrets
        docker compose build service broker web api webhook engine-1 setup
        [ -e clawdigger.yml ] || ask_settings
        has anthropic-api-key || ask_key
        has github-app.pem || create_app
        start ;;
    keys)
        ask_key
        start ;;
    app)
        docker compose build setup
        create_app
        start
        echo "If you do not need the earlier app any more, delete it: https://github.com/settings/apps" ;;
    limits)
        [ -e clawdigger.yml ] || fail "install it first: deploy/install.sh"
        line=
        ask_limits line
        set_line limits "$line"
        start ;;
    accounts)
        [ -e clawdigger.yml ] || fail "install it first: deploy/install.sh"
        id=$(sed -n 's/^github: {\(.*[{ ]\)\{0,1\}app_id: \([0-9]*\).*}$/\2/p' clawdigger.yml)
        now=$(kept_accounts)
        now=${now:-none}
        echo "Now: ${now#, accounts: }. The new list replaces this one."
        line=
        ask_accounts line
        set_app "${id:-ID}" "$line"
        start ;;
    check) check ;;
    *) fail "unknown: $1" ;;
esac
