# Installation

Deutsche Fassung: [installation_de.md](installation_de.md)

ClawDigger runs with Docker Compose on arm64 and amd64. You need a computer that is
always on, your own GitHub App and an API key of Anthropic. No port has to be open:
the service asks GitHub once a minute. [Webhooks](#webhooks) make it faster, if you want.

> At first, the service only keeps its results in its own database. It writes into pull
> requests as soon as you name the repositories, see [Write into pull requests](#write-into-pull-requests).

## From the source

For a branch without published images, such as one that you want to try: this builds the images, creates the
GitHub App with the right permissions, asks for the API key and starts everything. You only need Docker with
Compose, and a browser on the same computer. [How it works](how-it-works.md) explains the steps and why ClawDigger
needs which permission.

```sh
git clone --branch BRANCH https://github.com/OWNER/ClawDiggerTunnelVision && cd ClawDiggerTunnelVision
deploy/install.sh          # again after a change, to build and restart
deploy/install.sh keys     # enter another API key for Claude
deploy/install.sh app      # create the GitHub App again, or use another one
deploy/install.sh limits   # change the limits for the cost
deploy/install.sh accounts # let it work for other accounts, too, such as an organisation
deploy/install.sh check    # check keys and repositories, costs nothing
```

The rest of this guide is for the published images. If ClawDigger runs here already, see
[Update from an earlier version](#update-from-an-earlier-version).

## 1. Create the GitHub App

Everyone who runs ClawDigger creates an app of their own. It needs no server and no
web address.

1. Open [New GitHub App](https://github.com/settings/apps/new). For an organisation:
   *Settings*, *Developer settings*, *GitHub Apps*, *New GitHub App*.
2. Name: any name that is still free, for example `clawdigger-yourname`. Homepage URL:
   any address, for example that of your repository.
3. Webhook: remove the tick at *Active*. You can switch [webhooks](#webhooks) on later.
4. *Repository permissions*, nothing else:

   | Permission | Access |
   | --- | --- |
   | Contents | Read-only (Read and write only to [close conversations](#after-a-push) and to [propose a settings file](#activate-repositories)) |
   | Pull requests | Read and write (Read-only is enough as long as nothing is published) |
   | Issues | Read and write (optional, for the result of a [whole repository](#review-of-a-whole-repository), and for the 👀 on [commands](#commands-in-a-pull-request) if GitHub refuses it otherwise) |
   | Checks | Read and write (optional, shows the [state of a review](#state-among-the-checks), also needed to [approve](#approve-pull-requests)) |
   | Commit statuses | Read-only (optional, only to [approve](#approve-pull-requests) in private repositories) |
   | Repository security advisories | Read and write (optional, for possible security holes in a [whole repository](#review-of-a-whole-repository)) |
   | Metadata | Read-only (set by GitHub) |

5. *Where can this GitHub App be installed?*: *Only on this account*, or *Any account* for [several accounts](#several-accounts).
6. *Create GitHub App*. Note the *App ID* on the next page.
7. *Credentials*, *Key pairs*, *New key*. The browser saves a `.pem` file. GitHub needs
   this key before the app can be installed.
8. *Install App* on the left, choose your account, then *Only select repositories*
   and the repositories that should be reviewed.

## 2. Prepare the files

```sh
mkdir -p clawdigger/secrets && cd clawdigger
url=https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/deploy
curl -fsSLO "$url/compose.yml"
curl -fsSL "$url/clawdigger.example.yml" -o clawdigger.yml
```

Move the key file of the app to `secrets/github-app.pem`, and write the API key into
`secrets/anthropic-api-key`. Create a key of its own with a spending limit in the
[Claude Console](https://platform.claude.com/), so that there is a second limit.

The containers run as user 10001. Only this user should read the keys:

```sh
sudo chown -R 10001 secrets && sudo chmod 500 secrets && sudo chmod 400 secrets/*
```

Only the container `broker` gets these two keys. The service asks it for tokens that hold for an hour, for
one active repository and one purpose, and sends its requests to Claude through it. The containers that read
the files of strangers, `engine-1` to `engine-4` and `checkers`, reach neither the keys nor a network.

In `clawdigger.yml`, enter the app ID and the repositories. All other settings have
defaults that the file explains. Reviews are in English unless a repository names another
language in its `.clawdigger.yml`.

**Own GitHub Enterprise Server:** create the app there and set `github.url` to its
address. Without this line the service uses github.com. This has not been tested with
a real server yet.

## 3. Start

```sh
docker compose up -d
docker compose logs -f service
```

The log shows how many open pull requests it leaves out: at the first start the
service only notes them. From then on it reviews every new pull request, five minutes
after the last push. Drafts wait until they are ready.
If a pull request is merged or closed before its review starts, there is no review.

```sh
docker compose exec service /program check                     # check keys and permissions, costs nothing
docker compose exec service /program status                    # limits and jobs
docker compose exec service /program show 12                   # review of job 12
docker compose exec service /program review owner/name#34      # add one by hand
docker compose exec service /program review -force owner/name#34
docker compose run --rm --no-deps --entrypoint clawdigger-checkers checkers test    # do all analysers run?
```

`-force` also starts if a soft [limit](#limits) is reached, and `-deep` reads the whole change with the better model. Both
stand before the name of the repository.

## Settings in a repository

The file `.clawdigger.yml` in a repository changes the review there. It can also stand as
`config.yml` in the folder `.clawdigger`, next to [your own rules](#your-own-rules). Both are only read
from the target branch, never from the pull request.

If both files exist, only `.clawdigger.yml` counts, and nothing of the other one is added. The guide in the
pull request and the page of the repository on the web page then say so.

[`clawdigger_default.yml`](../internal/starter/clawdigger_default.yml) contains all settings with their
defaults. Copy it to `.clawdigger.yml` in your repository, and change or extend what you need. What
stands in the file wins over `review` in `clawdigger.yml`, so delete lines that the installation
should decide. The file may be newer than your service, see
[Unknown entries](#unknown-entries). An example with other values:

```yaml
language: German            # default: English, every language by its English name
clean_code:
  principles: [DRY, KISS]   # or "enabled: false"
ignore: [docs/generated/**] # added to lock files and other generated files
effort: medium
requirements:
  need_parent: [SYS-*]      # StrictDoc: requirements with these UIDs need a parent
  status: {enabled: true}   # default: false, see "Status of requirements"
  scope: {enabled: true}    # default: false, see "Scope of @relation markers"
batch: [outside]            # whose automatic reviews use the Batch API
rules: [openssf, kicad]     # default: [openssf]. Also vhdl, embedded, freertos, arduino, automotive,
                            # ears, sophist, incose, iso29148, or your own
after_push: true            # review the new part after every push
approve:
  enabled: true             # default: false, see "Approve pull requests"
# model: ...                # only those that the installation allows
# enabled: false            # no reviews in this repository
```

[Clean code principles](clean-code.md) explains the abbreviations for `principles`.

For languages other than English and German, the model of the guide translates the fixed texts
once at the first review, such as headings and checks. Until then they are English, and the
pictures of the severities stay so. `review.language` in `clawdigger.yml` has no effect any more.

If the file has an error, such as `after_push: maybe`, no review starts, and `/program status` shows the line.

### Unknown entries

If the file contains a setting or value that your version of the service does not know, for example a new
name under `rules`, the service leaves out only this entry. All others hold. The guide in the pull request,
the list of repositories and the page of the repository on the web page show a warning, the web page within
ten minutes. Guide and page name the entries with their lines.

- **A typing error looks the same.** So look at the warning: with `enabeld: false`, reviews still run.
- **Defaults instead of empty lists:** if a list contains only unknown values, the default holds.
- **Approvals:** as long as there is an unknown entry under `approve`, the service approves nothing and takes
  back its approvals, because the entry could be a restriction.
- **Many unknown entries:** with more than 50, no review starts.
- **Also in `clawdigger.yml`:** the overview of the web page and the log show the warning. A misspelt restriction
  does not hold: with `limit:` instead of `limits:`, the default limits apply. So look at the overview after every
  change. With `sign_inn:` instead of `sign_in:`, the web page does not start, and `sign_in` without a method that
  the service knows stops the whole start.

### Your own rules

Write your rules into Markdown files below `.clawdigger/rules` and name them in the settings:

```yaml
rules:
  - embedded                            # comes with ClawDigger
  - file: .clawdigger/rules/general.md  # with every change
  - file: .clawdigger/rules/go-api.md   # only if the change contains such files
    paths: ["api/**/*.go"]
```

A rule is best a question with an ID of its own. Findings name this ID, so take one that the
[rules of ClawDigger](../internal/review/rules) do not use:

```markdown
# Rules for our API

- **API-01** Does a handler pass internal error texts on to the client?
- **API-02** Does every new route have an entry in `docs/api.md`? Routes below `/internal` need none.
```

- **Only from the target branch:** a pull request cannot change the rules for its own review. New rules
  take effect once they are merged.
- **In addition:** your rules extend those of ClawDigger and replace none. The counter-check also holds for
  them. They cannot change limits, models or the approval.
- **Severity:** breaking a convention is `low`, unless it has worse consequences or your rule names a level.
- **Length:** all files together can have 20,000 characters. Every review that they fit pays for them.
- **Errors:** if a file is missing, empty or too long, no review starts, and the check says why. A file in the
  folder that the settings do not name has no effect.

### Write into pull requests

```yaml
publish: [owner/name]      # in clawdigger.yml
```

Restart the service afterwards: `docker compose up -d --force-recreate`. In these
repositories, every finished review appears in the pull request:

- **Reviewer's guide:** one comment that describes the change, with the result, the
  analysers, the cost and the tokens. The next review of the pull request replaces it.
- **Review:** the result and a list of all findings with their severity and a link to the
  comment on the line. Findings are unfolded while they are open and folded when they are
  done. Without findings there is no review. It never blocks, and it only approves if you
  [switch that on](#approve-pull-requests).

The app needs *Pull requests: Read and write*. If you change the permission later, GitHub
asks you to accept it for the installation. The service only uses the right to write for
these comments, everything else works with a token that can only read. If writing fails,
the service tries again four times. `/program status` names the reason.

A review from before can be written later, without a new one:

```sh
docker compose exec service /program publish 3                 # writes the review of job 3
```

Everyone who can read the repository then sees the findings and the cost. A small model
writes the description (`guide.model`, about a cent per review).

### State among the checks

With the permission *Checks: Read and write*, every review in the repositories under `publish`
also appears among the checks of its commit, under the name `ClawDigger`: first waiting, then
running, at the end with the result and the number of open findings. So you see that the service
is at work before it writes. The state follows within a minute. A waiting review shows in how many
minutes it starts, or how long it has been waiting if others are first. A push starts the time again.
To start it at once, write `@clawdigger review` or press *Start now* on the [web page](#web-page).
If `web.address` is set, the check links to that button while the review waits, so everybody who sees
the check also sees this address. GitHub itself only shows buttons in checks that are finished.
A running review lists its steps and shows which one it is at. It also lists
the titles of what was found so far. The counter-check still drops some of these candidates. After
it, and also at the end, the entry shows which ones.

The entry is green without open blocking findings and otherwise neutral. Neither blocks a merge,
and green alone is not an approval. If a review fails or is refused, the entry is neutral, too.

If you add the permission later, accept it for the installation. The service notices it within an
hour. Without it, everything else works all the same.

### After a push

A push after a review starts another one, again when nothing was pushed for five minutes.
Once every open finding on GitHub has a reply or its conversation is closed, one minute is enough
(`quiet_minutes_answered`). The service notices replies when it asks GitHub, once a minute.

While a pull request has a merge conflict, automatic reviews wait, also the first one, and the entry
among the checks says so. Otherwise the solution of the conflict would need a second review. The review
starts by itself after the push that solves the conflict, or a few minutes after a change of the
target branch has ended it. `@clawdigger review` starts it at once. A pull request that becomes a draft while its review waits is
reviewed once it is ready again.

A review after a push reads only the new part, without what came from the target branch, and looks at every
finding that still stands:

- **Fixed:** the comment on the line gets the note "Fixed with commit …" with the reason, and
  the finding is folded up. With an additional right, the service also closes the
  conversation, see below.
- **Still open:** no second comment. The finding stays in the list of the newest review.
- **New findings:** they come as another review, which then has the list.
- **Closed by hand:** a conversation that a person has resolved counts as done. The list, the
  result and the entry among the checks show this after a minute or two, without another review.
  The same holds if somebody opens the conversation again.

**Cost:** reading the code around a change costs more than the change itself. A push of up to 400
new lines therefore gets one search and one counter-check, instead of three searches as in the first
review. Expect about half a dollar for it with `claude-sonnet-5-6`, or more in a large project.

Pushes with only generated files or data start no review, except for a `Cargo.lock` with something
new to report, see the list of known vulnerabilities below. `after_push: false` switches these
reviews off. A single one is then possible with `@clawdigger review` in the pull request.

**Close conversations (optional):** GitHub only lets an app resolve a conversation if it may
write code. If you want that, set *Contents: Read and write* in the app and accept it for the
installation. The service only uses this right for that and to [propose a settings
file](#activate-repositories): git and all other requests keep their smaller tokens. But whoever gets hold of the private key of the app could then push code.
Protect your main branch with a rule that also holds for apps. Without the right, the
conversations stay open.

### Approve pull requests

```yaml
approve:                    # in .clawdigger.yml of the repository
  enabled: true
```

For `approve`, the file on the default branch decides, also for pull requests into other branches. A change takes
effect within ten minutes. The repository also has to be one in which the service writes comments.
There, the app approves a pull request, and GitHub shows a green tick next to its name. Fixed rules
decide about it, never the model. All of them must be met:

- The newest commit has a finished review, against the same target branch. If only the target branch was
  merged into it, the review before that is enough.
- Every finding is fixed or its conversation is closed, also the small ones. All other conversations
  in the pull request are closed, too.
- The checks of the commit are green: none failed or still running, and at least one passed. Skipped
  ones do not matter, cancelled ones count as failed.
- The pull request is no draft, does not come from a fork and was not opened by the app itself.
- It changes no files that the review does not read: lock files, other generated files and those under
  `ignore`. Here the settings of the target branch count, as for the review itself. A file that was
  left out counts as unread until the command `review deep` has read the whole change.
- It changes no files that only a person may approve. These are by default the workflows and settings
  of GitHub, `CODEOWNERS`, the settings of ClawDigger, and changes to databases and infrastructure. `not_files`
  replaces this list. If yours contains `.clawdigger.yml`, the folder `.clawdigger` always belongs to it:

```yaml
approve:
  enabled: true
  not_files: [.github/**, CODEOWNERS, docs/CODEOWNERS, .clawdigger.yml, .clawdigger/**, "**/migrations/**", "**/*.sql", "**/*.tf"]
```

The patterns are written as in `ignore`, but are stricter: upper and lower case count as the same, and
a pattern that names a folder always covers everything in it.

A new push takes the approval back within a minute, and so does everything else that breaks a rule,
such as a conversation that somebody opens again. With webhooks, it usually takes only a few seconds
after a push, unless the service is just busy with another repository. GitHub can also do it by
itself at once: switch on *Dismiss stale pull request approvals when new commits are pushed* in the
ruleset of the branch. This then also applies to the approvals of people. If you use webhooks, the
service can notice a check that fails later, or passes when it runs again, only after ten minutes.
If you dismiss the approval yourself, it does not come back for this commit. If you switch the
setting off, approvals that stand already stay. Under `review` in `clawdigger.yml`, the same setting
is the default for all repositories. The log of the service says for every commit why it has no
approval.

**Before you switch it on:** everybody who may change `.clawdigger.yml` or the folder `.clawdigger` on the default branch can do
so, therefore protect this branch. If a branch needs an approval before a merge, that of the app can
count and replace the look of a person. The author of a pull request can close the findings
themselves, if GitHub allows them to close conversations, and then gets the approval without a fix.
The rules rely on a review by a language model, which overlooks things. It also reads the text of
the pull request, which could try to influence it.

The app needs *Checks: Read and write*, and in a private repository also *Commit statuses: Read-only*.
If the branch is protected and only some people may dismiss reviews, add the app to them.

### Commands in a pull request

In the repositories under `publish`, the service also reads comments. Write the command at the
beginning of a line in the conversation of the pull request:

| Command | Effect |
|---|---|
| `@clawdigger review` | reviews what is new. Without an earlier review or without a new commit, it reads the whole change, at full cost |
| `@clawdigger review deep` | reads the whole change again with the better model (`deep.model`) |
| `@clawdigger review force` | the same as `review`, also beyond the limits. `review deep force` works, too |
| `@clawdigger guide` | writes the reviewer's guide again |
| `@clawdigger resolve` | closes all open conversations of the service, needs the right above |
| `@clawdigger help` | lists the commands |

- **Name:** the bot has the name of your GitHub App as it stands in its address
  `github.com/apps/NAME`. GitHub may not suggest it while you type. It works all the same.
- **Who:** only maintainers. `people.commands` and `people.deep` in `clawdigger.yml` also take
  `collaborators` and `outside`. Everybody in these groups can spend your money, `force`
  included. Commands of all others are ignored without an answer.
- **Seen:** a command that the service carries out gets a 👀 first, also while another review
  still runs. If GitHub refuses it, the log says so. Then the app may need *Issues: Read and
  write*, too. Commands work all the same without the 👀.
- **Limits:** if a limit holds up an automatic review, the service says so once and not again
  after every push, until the next review is done. Who asks for a review always gets an answer.
- **When:** the service looks once a minute and answers with a comment. Reviews on command do not
  wait for batches and also take drafts and pull requests of people who are not reviewed otherwise.
- **Where:** comments on a line of code and texts of reviews are not read, nor are commands
  that were added to a comment later.

If a review does not fit into the limits or has to wait for them, the service says so in the pull
request, with the command that starts it all the same if the limit is a soft one.

### Limits

`limits` in `clawdigger.yml` holds the dollars for 5 hours, a week and a month, and which of them are hard:

```yaml
limits:
  five_hours: 6
  week: 23
  month: 100
  hard: [month]    # [] is the default: all of them are soft
```

| | Soft limit | Hard limit |
| --- | --- | --- |
| New review | waits until its estimate fits | the same |
| Review that runs | is finished, and can exceed the limit | stops before the request that could exceed it, and goes on later with the answers so far |
| `@clawdigger review force` | starts it all the same | does not help |

- **Before every request** the service compares a hard limit with what this request can cost at most, so it stops a
  little early, up to about half a dollar. A limit below 2 dollars is therefore no good hard one.
- **What is lost:** a search that was interrupted begins anew and is paid again. If a whole limit is too low for a single
  one, the service gives up and says so.
- **Batches** that Claude already has are paid in any case, so they can exceed a hard limit a little.
- **Typing errors** here are errors, and the service does not start. Otherwise a limit could be soft without your
  noticing it. Elsewhere, unknown entries are only left out and reported.
- **Other programs** with the same key do not count here. So also set a limit for the key in the Claude Console.

Restart the service after a change: `docker compose restart service`. For an installation from the source,
`deploy/install.sh limits` asks for everything and restarts it.

### Several reviews at once

```yaml
reviews_at_once: 2    # in clawdigger.yml, from 1 to 4
```

So many reviews run side by side, each in a container of its own, `engine-1` to `engine-4`. All four containers
always run, but without a review they need next to nothing. With one, each can use up to 2 GB of memory.

- More of them only help if many pull requests wait.
- A pull request never has two reviews at the same time.
- All of them together keep to the limits. A new review also leaves room for what the others will probably still cost.

Restart the service after a change: `docker compose restart service`.

### Webhooks

Without webhooks, the service asks GitHub once a minute. With them, GitHub reports news itself:
a command such as `@clawdigger review` then works within seconds. Automatic reviews still wait
`quiet_minutes` after the last push, or less once [all findings are answered](#after-a-push).

You need a name on the internet and a reverse proxy with HTTPS. A container of its own receives
the webhooks. It checks the signature of GitHub and only tells the service which repository to
look at. It has no database, no API key, no key of the app and not even your settings.

For Nginx Proxy Manager, there is also a guide with a check after every step:
[Webhooks behind Nginx Proxy Manager](webhooks-nginx-proxy-manager.md).

**1. Receiver.** Create a secret, and enter the address in your network in the file `.env`. If
the web page is on, `COMPOSE_PROFILES` contains both names:

```sh
openssl rand -hex 32 | sudo tee secrets/webhook-secret > /dev/null
sudo chown 10001 secrets/webhook-secret && sudo chmod 400 secrets/webhook-secret
```

```sh
COMPOSE_PROFILES=web,webhook
CLAWDIGGER_WEBHOOK_ADDRESS=192.168.1.20    # without this line only on the computer itself
CLAWDIGGER_WEBHOOK_PORT=8081
```

Then `docker compose up -d`.

**2. Reverse proxy.** It should only let `POST /webhook` through to this port. **Never publish
the port of the web page.** For Nginx Proxy Manager:

- *Details*: your name, scheme `http`, address of the computer, port `8081`. *Cache Assets* and
  *Websockets Support* stay off: with *Cache Assets*, paths such as `/web.css` pass the filter.
- *SSL*: a certificate, *Force SSL*. Check after saving that *Force SSL* is still on.
- *Custom locations*: empty.
- *Advanced*: the content of
  [deploy/nginx-proxy-manager.conf](../deploy/nginx-proxy-manager.conf). It refuses all other
  paths and methods, all senders except GitHub and everything above 5 MB. Bring the addresses in
  it up to date first, the command stands in the file.

If the log of the proxy host shows a private address as *Client* for deliveries of GitHub, the
proxy does not see the real sender, for example because of the NAT of Docker or of the router.
Repair that, or remove the lines `allow` and `deny all;`. The same goes for Cloudflare in front of
it: switch its proxy off for this name (*DNS only*). The signature protects in any case.

Limiting the number of requests is optional. The zone does not fit into *Advanced*, it needs
the file `/data/nginx/custom/http_top.conf` of Nginx Proxy Manager:

```nginx
limit_req_zone $binary_remote_addr zone=clawdigger:1m rate=5r/s;
```

Then add to `location = /webhook`: `limit_req zone=clawdigger burst=20 nodelay;` and
`limit_req_status 429;`.

**3. GitHub App.** In the settings of the app:

- *General*, *Webhook*: *Active*, URL `https://webhook.example.com/webhook`, the secret from the
  file, *SSL verification* on.
- *Permissions & events*, *Subscribe to events*: *Pull request*, *Issue comment* (needs the
  permission *Issues*) and *Pull request review thread*.

Under *Advanced*, *Recent Deliveries*, GitHub shows every delivery and the answer. 202 means that
the service looks at the repository, 200 that there was nothing to do, 401 that the secret is
wrong, 403 that the proxy has refused the sender.

GitHub does not repeat a lost webhook. Therefore the service still looks by itself, every ten
minutes. If no webhook arrives for a day, it looks once a minute again.

### Web page

A page in your network shows the reviews with their findings, the queue, the limits, the
consumption per day and the repositories with their cost. It is off by default. Write the
address of the computer into the file `.env` next to `compose.yml`:

```sh
COMPOSE_PROFILES=web
CLAWDIGGER_WEB_ADDRESS=192.168.1.20    # without this line only on the computer itself
CLAWDIGGER_WEB_PORT=8080
```

After `docker compose up -d`, the page is at `http://192.168.1.20:8080`.

**The page needs a sign-in:** without the [sign-in](#sign-in-on-the-web-page) it does not start, and
`docker compose logs web` says so. If you want none, write `open_to_everyone: true` under `web` in
`clawdigger.yml`. Then everyone who reaches this address reads the findings, also
those of private repositories, can activate and pause repositories, can start
waiting reviews at once and [reviews of whole repositories](#review-of-a-whole-repository), which cost money up to your
limits. In both cases, never enter an address that is open to the internet. The page runs in a container of its own without the keys
of the service and without access to the database. It asks the service for everything, and the service checks every order.

The links in the upper right corner lead to ClawDigger's own repository. For the number of stars
the container asks GitHub at most every six hours; without access to the internet it is left out.

Below the name stands the version that runs, and whether a newer one exists, with a link to its
release notes. The container asks GitHub for that at most once an hour. The page does not install
anything, see *Update* under [Good to know](#good-to-know). The page for signing in does not show the version.

The page updates itself while it is open. Changes appear within about two seconds, and what you are
typing stays. A small script of ClawDigger does this over a normal connection (Server-Sent Events), so a reverse
proxy needs no WebSockets. In a browser without scripts, the page is loaded again from time to time.

*Repositories* lists the repositories of `clawdigger.yml` and all others in which the GitHub App is
installed, see [Activate repositories](#activate-repositories). *Details* shows which commands ran
how often, who started them, with which models and at what cost. Reviews that were
ordered before this was recorded stand there as *not recorded*.

*Start now* in the queue starts a review at once that waits for further pushes, for its next attempt or
for the Batch API. It does the same as `@clawdigger review`:
the limits still hold, and a review in the Batch API goes on without it, at the full price.

Under *Details* you can also **pause** a repository:

- Nothing new is reviewed. A review that has begun is still finished and written.
- A new pull request gets a comment that says so once, and so does every command.
- When you end the pause, the reviews that were left out in open pull requests start by
  themselves, within the limits. Commands have to be written again.

The comments only appear in repositories in which the service writes.

For a name such as `clawdigger.lan` instead of the IP address, add it to
`clawdigger.yml`: `web: {names: [clawdigger.lan]}`.

### Activate repositories

Install the GitHub App in another repository, and it appears under *Repositories* by itself,
at the latest after ten minutes or at once with *Update the list*. It is **not activated** at first:
the service reviews nothing there, writes nothing and costs nothing. On the page you choose:

- **Activate:** as if the repository stood under `repositories` and `publish` in `clawdigger.yml`.
- **Activate, but write nothing on GitHub** (under *Details*): the results only stand on the page.
- **Deactivate:** ends both. A review that has begun is still finished, but not written any more.

It takes effect within about a minute, without a restart. Pull requests that are open at that time
are only reviewed after a command. The repositories in `clawdigger.yml` stay active as before, the
page can only pause them. The choice is kept in the database, and stays with a repository that gets a new name.

When you activate a repository without a settings file, the service opens **one pull request**
that adds the file, with the content of [`clawdigger_default.yml`](../internal/starter/clawdigger_default.yml).
Its values win over `review` in `clawdigger.yml`. If you close it, the service does not
open another one. For this, the app needs *Contents* and *Pull requests: Read and write*. Without
these rights, *Details* shows a link to create the file on GitHub, as for repositories
from `clawdigger.yml` and those where nothing is written.

### Several accounts

One installation can work for several accounts, for example for you and your organisations. GitHub only lets an
app that is **private** be installed by the account that owns it. So it takes three steps:

1. Name the accounts, with `deploy/install.sh accounts` or in `clawdigger.yml`, and then restart `broker` and `service`:

   ```yaml
   github:
     accounts: [my-organisation, another-one]
   ```

2. Make the app public: in its [settings](https://github.com/settings/apps), *Advanced*, *Make public*.
3. Open `https://github.com/apps/NAME-OF-THE-APP/installations/new` and choose the organisation, then *Only select
   repositories*. If you are not an owner of the organisation, GitHub asks one of them.

After that, the repositories appear on the web page, where you [activate](#activate-repositories) them.

**What does public mean?** Everybody on GitHub sees the name of the app and can install it. Your code, reviews and web
page do not become public. ClawDigger only works for the accounts in the settings and for the owners of the repositories there. The
container with the keys checks that, so for others it neither reads anything nor costs anything. The web page and
`check` only name up to ten of them, in case you have forgotten an account.

### Sign-in on the web page

People sign in with their GitHub account, with a name and a password, or either way. The password
is meant for when GitHub is not available. As soon as one of the two is set up, nothing can be
seen or changed without signing in.

For Nginx Proxy Manager, there is also a guide with a check after every step:
[Web page with sign-in behind Nginx Proxy Manager](web-page-nginx-proxy-manager.md).

**GitHub.** In the settings of your GitHub App:

1. *General*, *Redirect URI*: the address of the page as in your browser, with
   `/sign-in/github/callback` at the end, for example
   `https://clawdigger.example.com/sign-in/github/callback`. It has to match exactly. GitHub
   does not have to reach it, only your browser. *Request user authorization (OAuth) during
   installation* stays off.
2. Note the *Client ID*. It is not the app ID.
3. *Credentials*, *Client secrets*, *New secret*. It goes into a file next to `compose.yml`, not into the
   folder `secrets`, which the web page cannot read:

```sh
sudo install -d -m 500 -o 10001 web-secrets
sudo sh -c 'umask 077; cat > web-secrets/github-client-secret'    # paste, Enter, Ctrl+D
sudo chown 10001 web-secrets/github-client-secret
```

**Password.** This asks for a new password of at least 12 characters and prints its hash:

```sh
docker compose run --rm --no-deps web password
```

Then in `clawdigger.yml`:

```yaml
web:
  address: https://clawdigger.example.com    # as in the browser, without a path
  sign_in:
    github:
      client_id: Iv23...
      client_secret_file: /run/web-secrets/github-client-secret
      accounts: [your-name, colleague]       # only these GitHub accounts
    password:
      name: admin
      hash: v1:...                           # the line that the command has printed
```

Leave out `github` or `password` if you do not want it. Then
`docker compose up -d --force-recreate service web`. Both need the change: the web page shows the form, and the
service decides who may sign in.

- **Accounts:** only those in the list, by their name on GitHub or by their number. All of them may
  do everything on the page. Rights in the repositories do not matter.
- **Names can change hands:** if somebody renames their account, anybody can take the old name. So
  ClawDigger keeps the number of the account that first signs in under a name, and refuses any
  other one later. No command deletes this number. If a different person is meant to have the name,
  write the number of their account into the list instead of the name: `gh api users/NAME --jq .id`.
  The page also shows it when it refuses the account. A number is safe from the start. The same
  holds for `people.allow` in `clawdigger.yml`.
- **Blocked names:** a name in `people.block` blocks whoever has it. Accounts that show up here under it
  from then on stay blocked after they are renamed, and so does the one kept for the name when it was
  allowed. If somebody was renamed before you block them, or to block only one account, write the
  number.
- **Names in quotes:** a name that only consists of digits needs quotes, such as `"12345"`. Without
  them, it is the number of another account. Names such as `"on"` or `"renovate[bot]"` need them, too.
- **HTTPS:** without it, everybody who can listen in your network can read the password and take
  over a session. Put a reverse proxy with a certificate in front of the page, but keep it in
  your network: if the internet reaches the same proxy, a name that only exists in your network is
  no protection, so the proxy also needs a list of the addresses that may use it (*Access Lists*
  in Nginx Proxy Manager). First check in the log of the proxy host that visitors from the internet
  appear with their public address as *Client*. If they appear with a private one, for example
  because of the NAT of Docker or of the router, the list lets them in. The proxy has to pass on the header `Host`, as Nginx Proxy Manager does by
  itself. With `CLAWDIGGER_WEB_ADDRESS`, the port of the page stays reachable without
  encryption. Close it with a firewall for all but the proxy.
- **Wrong passwords:** after five in a row, only one attempt every 30 seconds is checked, for
  everybody together. GitHub still works then.
- **How long:** a sign-in lasts for 24 hours. A restart of the web page ends all of them. If you
  remove an account from the list, restart both: `docker compose up -d --force-recreate service web`.

### API and MCP server

Programs read reviews, repositories, limits and consumption over an API, and language models such as Claude
the same over an MCP server (Streamable HTTP, protocol version 2026-07-28 and the earlier ones from 2025-03-26 on). With the right access token, they also pause repositories and start reviews. Both are off by default. They need the
[sign-in on the web page](#sign-in-on-the-web-page), because people create the access tokens there.

Add to the file `.env`, and keep
other names in `COMPOSE_PROFILES`, such as `webhook`:

```sh
COMPOSE_PROFILES=web,api
CLAWDIGGER_API_ADDRESS=192.168.1.20    # without this line only on the computer itself
CLAWDIGGER_API_PORT=8082
```

After `docker compose up -d`, create a token on the web page under *Access tokens*. It is shown only once:

```sh
curl -H "Authorization: Bearer $TOKEN" http://192.168.1.20:8082/api/v1/status
claude mcp add --transport http clawdigger http://192.168.1.20:8082/mcp --header "Authorization: Bearer $TOKEN"
```

| API | MCP tool | Answer |
| --- | --- | --- |
| `GET /api/v1/status` | `get_status` | version, limits of the server, what runs or waits |
| `GET /api/v1/repositories` | `list_repositories` | repositories with state and cost |
| `GET /api/v1/reviews` | `list_reviews` | reviews that have ended, with `repository`, `pull_request`, `before` and `limit` |
| `GET /api/v1/reviews/ID` | `get_review` | one review with its findings |
| `GET /api/v1/usage` | `get_usage` | cost per day, repository and model, with `days` |

With *Read and write*, and a budget where it costs money. `REPO` stands for `/api/v1/repositories/owner/name`:

| API | MCP tool | What happens | Budget |
| --- | --- | --- | --- |
| `PUT REPO/pause` | `pause_repository` | nothing new is reviewed there | no |
| `DELETE REPO/pause` | `resume_repository` | the pause ends | yes |
| `POST REPO/pulls/NUMBER/reviews` | `review_pull_request` | review of a pull request, with `deep` | yes |
| `POST REPO/full-reviews` | `prepare_full_review` | estimates the review of the whole repository, with `deep` | no |
| `POST /api/v1/reviews/ID/start` | `start_full_review` | starts it, with `max_dollars`, `batch`, `start_at` and `finish_by` | yes |
| `POST /api/v1/reviews/ID/stop` | `stop_full_review` | stops it, with `at_once` | no |
| `PUT REPO/activation` | | activates the repository, with `write_on_github` | yes |
| `DELETE REPO/activation` | | deactivates it | no |
| `POST /api/v1/repositories/search` | | fetches the list of repositories from GitHub | no |
| `GET /api/v1/actions/ID` | `get_action` | what has become of an action | no |

```sh
curl -H "Authorization: Bearer $TOKEN" --json '{"deep": false}' http://192.168.1.20:8082/api/v1/repositories/OWNER/NAME/pulls/12/reviews
```

`start` also starts the review of a pull request that waits, for example for further pushes. An answer waits for the service for
up to 12 seconds. If it takes longer, it is a 202, and `actions/ID` tells the rest. 403 means that the token may not do that, and
409 that the service has refused it.

Under `http://192.168.1.20:8082/api/v1/docs` you can read about the API and try it out in the browser. *Authorize* takes
the token, and the browser forgets it with the page. The page loads nothing from the internet. It and the
description for programs, `GET /api/v1/openapi.json`, need no token, but they contain no data of yours.

- **Everybody manages their own tokens.** You see, change and revoke only those that you have created. A change holds
  from the next request on.
- **What a token may do:** for the API and for the MCP server you choose separately between no access, *Read* and *Read and write*.
  Settings of the server, tokens and approvals of pull requests cannot be reached with any of them.
- **Budget:** a token only starts reviews within its budget per month, and the limits of the server hold as well. The default is
  0, and then it can start none, end no pause and activate no repository. The service checks the budget before every review, and before every
  part of a whole repository. Estimates can be wrong, so a single review can exceed it. Automatic reviews do not count for it,
  also those that begin because a token has ended a pause.
- **What a token sees:** it reads the repositories that you choose. The right belongs to the number of a repository on GitHub:
  it stays after a new name, and does not pass to another repository that takes over the old one. Of findings that could be security holes
  it only learns that they exist, unless you allow more. Those that the service has written into a pull request are not held back.
  The messages of the analysers need this right, too, because nobody has judged them.
  The limits in `status` count for the whole server.
- **A language model sends what it reads to its provider.** Titles and findings also contain text of strangers, which
  could try to steer it. The answers say so, but that is no protection. So give a token only what it needs. Without a budget, a
  language model can still prepare the review of a whole repository, and you start it on the web page.
- **How long:** a token ends on the day that you choose, at once when you revoke it, and when the person who created it
  may no longer sign in to the web page. If you take somebody out of `clawdigger.yml`, restart service and web page:
  `docker compose up -d --force-recreate service web`. ClawDigger only keeps a hash of it, in the database.
- **HTTPS:** without it, everybody who can listen in your network can read the token. Put the same reverse proxy
  in front as for the web page, with the same list of addresses, and add the name to `clawdigger.yml`:
  `api: {names: [clawdigger-api.example.com]}`. Then `docker compose up -d --force-recreate api`. The API only answers
  under this name and its IP address.
- **Not for the internet:** Claude on the web and on the phone calls MCP servers from the internet, so it cannot reach this one.
  Claude Code on a computer in your network can.
- **At most 60 requests a minute** for each token, after that the answer is 429.

### Review of a whole repository

On the page of a repository, *Standard* and *Deep* prepare a review of all files as they are
now. *Deep* uses the model of `deep.model`. First you see the expected cost, and nothing starts
before you confirm it.

The expected cost is a guess. It becomes better with every finished part of a whole repository,
because the service then uses its own numbers for the model. The real cost can still be higher.

There you also choose how it runs:

- **Batch API:** half the price, but every step of the model waits for a batch, which mostly takes
  less than an hour and at most 24. Up to 8 parts wait side by side, and still a review takes many
  hours. If Anthropic does not get to a request within 24 hours, this one step goes out at the full
  price.
- **Finished by about:** an optional time for the Batch API, at most a day after the start. The
  service expects 10 minutes for every part without batches. As soon as the rest only just fits
  before that time, it goes on without batches, one part after the other. This costs more, at most
  about as much as without the Batch API. It is no guarantee: the limits still hold, and reviews of
  pull requests still come first.
- **Start scheduled:** opens a field for the time. The review starts when it is this time next, in
  the time zone of the container (`TZ` in `.env`), and reviews the commit of the estimate. Until
  then, *Stop* takes it back at no cost. The time that the field suggests is a setting in
  `clawdigger.yml`:

  ```yaml
  whole_repository:
    start_at: "04:00"
  ```

Both can be combined. What applies to every review of a whole repository:

- The review runs in parts of about 2000 lines. The limits hold before every part. If they are
  used up, it waits and goes on by itself, so a large repository can take several days.
- Reviews of pull requests come first between two parts, but they share the same limits.
- *Stop* begins no new part, but parts that have begun are still finished and go on to cost money.
  *Stop at once* gives them up, too: waiting batches are taken back and only cost something if the
  model is already working on them. Finished parts become the result either way.
- *Continue* appears after a review that ended before its last part. It only reviews the parts that
  are left, in the same commit, and shows their cost first. The result has all parts and is written
  into the same issue. New findings that could be security holes get another private draft, because
  you may have changed the first one. To review newer commits, start from the beginning.
- Data, generated files, drawings and files above 400 kB are left out.
- With the additional rules for `kicad`, schematics and boards count with the size of their
  description in words, so larger ones are reviewed, too.

In repositories in which the service writes, the result becomes an **issue**. In a public repository,
everybody can read it. So findings that could be security holes are not in it: the issue only
says that there are some. When in doubt, a finding counts as one. They go into a private draft
under *Security*, *Advisories*, which only the administrators of the repository and people they
add can read. For this, the app needs *Repository security advisories: Read and write*. Without
this permission, and in private repositories, where GitHub does not offer such drafts, these
findings only stand on the web page.

If you add the permission later, accept it for the installation, too. Then
`docker compose exec service /program publish JOB` writes the draft and brings the issue up to
date. The number of the job is in the address of its page.

### Additional rules for hardware, embedded systems and vehicles

These rules are switched off by default. Choose those that fit the repository:

```yaml
rules: [openssf, kicad, vhdl]
```

Your list replaces the default, which is `[openssf]`, see [Criteria of the OpenSSF](#criteria-of-the-openssf).

| Name | Rules for | In addition |
| --- | --- | --- |
| `kicad` | circuits, boards and parts lists in KiCad 6 and later | schematics and boards are described to the model in words |
| `vhdl` | clock crossings, resets, latches, widths, state machines, test benches | syntax check with GHDL |
| `embedded` | interrupts, DMA, watchdog, flash, updates, all controllers | |
| `freertos` | API in interrupts, priorities, mutexes, stack, also ESP-IDF | |
| `arduino` | `millis()`, interrupts, 16-bit `int`, pins | cppcheck also reads `.ino` files |
| `automotive` | signals, monitoring of messages, bus-off, diagnosis, safety | |

They can be combined, for example `[embedded, freertos, automotive]`. `freertos` and
`arduino` do not switch on `embedded`. Every name makes each review a little more
expensive, `kicad` and `vhdl` only if the pull request changes such files.

- **KiCad:** the diff of a board mostly consists of coordinates. The service therefore
  compares both states itself and tells the model which components, connections, tracks
  and copper areas changed. Connections of a schematic are found for each sheet, buses are
  not resolved. This does not replace ERC and DRC of KiCad. Files in the old
  format of KiCad 5 stay in the diff. The number of reviewed lines counts the lines of this description.
- **VHDL:** GHDL only reads the files. It does not compile them and does not miss
  packages that it does not know.
- **Automotive:** the rules are no proof of conformity with ISO 26262, MISRA or a UN
  regulation.

### Additional rules for written requirements

Four more names of `rules` check how requirements are written. Each has its own switch, and all
are switched off by default. To switch one off again, delete its name from the list:

```yaml
rules: [openssf, ears, incose]
```

| Name | Rules for |
| --- | --- |
| `ears` | sentence patterns with While, When, Where, If/then, and missing requirements for unwanted cases |
| `sophist` | what gets lost in language: hidden actors and processes, generalisations, open conditions; sentence template |
| `incose` | characteristics and rules of the INCOSE Guide to Writing Requirements, version 4, with their numbers |
| `iso29148` | qualities of a requirement and of a set, wording, attributes and traces by ISO/IEC/IEEE 29148:2018 |

- They read requirements in every language, in StrictDoc, ReqIF, Doorstop, Sphinx-Needs, Markdown,
  reStructuredText, AsciiDoc, LaTeX, text and YAML files. Other changes do not become more expensive.
- Only requirements that the pull request adds or rewrites count. The template, obligation words
  and glossary of the project win over the sets.
- A weak wording has the severity low and does not block. Two readings that lead to noticeably
  different behaviour, contradictions and requirements that nobody can verify are medium. High is only for a wording
  that endangers people, devices or data.
- The sets overlap. One or two are enough for most projects, and each one costs a little more.
- The rules are a selection in our own words. They are no proof of conformity with the standard or
  the guide.

### Criteria of the OpenSSF

The name `openssf` in `rules` watches over a part of the criteria of the
[OpenSSF Scorecard](https://github.com/ossf/scorecard/blob/main/docs/checks.md) and the
[Security Baseline](https://github.com/ossf/security-baseline). It is the only set that is switched on
by default. A list in `.clawdigger.yml` replaces the one of the installation. So name `openssf` in it, too, if you
switch on other rules, or leave it out to switch it off:

```yaml
rules: [openssf, kicad]     # both
# rules: []                 # no additional rules
```

**In a pull request**, only what gets worse counts. What was missing before is no finding. These
checks work without the model:

| Rule | Meaning | Severity |
| --- | --- | --- |
| `binaries` | new compiled program, such as `.exe`, `.so`, `.jar` or `.pyc` | medium |
| `sast` | the last security analysis of the code is gone from the workflows or switched off | medium |
| `signing` | the workflows still publish releases, but no longer sign them | medium |
| `security-policy` | `SECURITY.md` is gone | low |
| `license` | the license file is gone | low |
| `contributing` | `CONTRIBUTING.md` is gone | low |
| `updates` | the settings of Dependabot or Renovate are gone | low |
| `fuzzing` | the fuzzing is gone | low |

The model also gets rules for what needs judgement, for example an analysis that covers fewer
languages than before, or an action that is no longer fixed by its hash. This makes reviews of changes to
YAML, JSON, TOML, Markdown and text files and files without an ending a little more expensive.

**In the review of a whole repository**, a table shows for every criterion whether it is met, missing or
cannot be seen in the files. It stands in the issue and on the web page, is no finding and blocks nothing.

- The service only reads the files. The protection of branches, CodeQL in its default setup and
  OSS-Fuzz stand elsewhere, and so does a security policy for the whole account.
- It recognises common tools by their names in the workflows. It can miss an uncommon one.
- Dangerous workflows, rights of tokens, dependencies without a fixed version and known
  vulnerabilities are not in the table. Every review checks the first three without this setting,
  and known vulnerabilities only [for Rust](../README.md#static-analysers).
- Files that `ignore` names do not count as compiled programs, for example `ignore: ["tests/data/**"]`.
  `gradle-wrapper.jar` is fine if a workflow checks it with an action of Gradle.
- The table is not the score of the Scorecard and no proof for the Baseline or the Best Practices Badge.

### Requirements in StrictDoc

If a pull request changes files with the ending `.sdoc` or code with
`@relation(UID, scope=...)`, the service checks the tree of requirements itself, without
a model. It only reports what the pull request causes:

| Rule | Meaning | Severity |
| --- | --- | --- |
| `syntax` | document not readable (only coarse errors) | medium |
| `duplicate-uid` | UID used twice | medium |
| `missing-target` | parent or child does not exist | medium |
| `cycle` | circle in the tree | medium |
| `without-parent` | new requirement without a parent | low, with `need_parent` medium |
| `lost-parent` | parent removed | low |
| `without-code` | last `@relation` in the code removed | low |
| `unknown-requirement` | code names a requirement that does not exist | low |

Without `need_parent`: if all other requirements of a document have a parent, a new one
needs one as well. `need_parent: []` switches off the check for parents. The model also
gets the parents, children and places in the code of every changed requirement and checks
whether they fit together. `strictdoc_config.py` is never run. The service only reads from
it which documents belong to the project, in the state before the change.

#### Status of requirements

If you switch it on, the review also checks whether the status of a requirement fits the change:

```yaml
requirements:
  status:
    enabled: true
    proposed: [Proposed, Draft]           # not approved yet
    agreed: [Agreed, Approved, Accepted]  # approved, but not finished
    implemented: [Implemented]
    verified: [Verified]
```

The lists are the defaults. They say what your project calls the four stages. Upper and lower case
are the same, and a list that you leave out keeps its default. `verified: []` means that you have no
such status. A requirement with a status that is not listed is not judged.

| What | Found by | Severity |
| --- | --- | --- |
| The change adds code with `@relation` for a requirement that is still proposed (`unapproved`) | fixed check | medium |
| The change implements a proposed requirement without naming it | model | low |
| A requirement is now implemented or verified, but its status does not say so | model | low |
| The change raises a status too far, or a requirement no longer holds | model | low |

- `medium` keeps the verdict open until somebody approves the requirement or answers the finding. If the
  pull request itself raises the status to agreed or higher, there is no message, because whoever merges it decides.
- Only what the pull request causes counts. Code that already named a proposed requirement before is not reported.
  After a new UID, the service recognises a requirement by its `MID`, otherwise by its title. A review of the whole
  repository reports all code for proposed requirements.
- The service never changes a status itself.
- The model gets the status of the touched requirements and a list of up to 100 that are proposed or agreed. This
  makes every review a little more expensive, also those that touch no requirement.

#### Scope of @relation markers

If you switch it on, the review also checks whether the markers that link code to requirements
cover the smallest unit that makes sense, mostly one function:

```yaml
requirements:
  scope:
    enabled: true
    max_uids: 3        # at one function, or for a whole file
    max_places: 5      # in the code for one requirement, without tests
    long_function: 40  # lines
    min_block: 5       # lines
    min_share: 80      # percent
```

The numbers are the defaults. They are experience and no standard. A number that you leave out keeps its default.

| What | Found by |
| --- | --- |
| A file names more than `max_uids` requirements with `scope=file` (`scope-file`) | fixed check |
| One function, class or block names more than `max_uids` requirements (`scope-many`) | fixed check |
| A requirement has more than `max_places` places in the code (`scope-places`) | fixed check |
| A marker covers a single line in a function (`scope-line`) | fixed check, only Python |
| A marker covers a block in a function that is not longer than `long_function` (`scope-block`) | fixed check, only Python |
| A marker covers a block with fewer than `min_block` lines in a longer function (`scope-small-block`) | fixed check, only Python |
| Less than half of a function longer than `long_function` serves the requirement | model |
| Less than `min_share` of the functions of a class or file serve the requirement | model |

- Every finding has the severity low and does not block the verdict.
- Only what the pull request makes worse counts. A review of the whole repository reports everything.
- Outside of functions, lines and blocks are always fine, for example for constants or in workflows.
- In other languages than Python, and in files over 400 kB, the model gets no sizes and only judges what is obvious.
- It only costs something if the change adds or changes a marker.

## Good to know

- **Your code goes to Anthropic:** the changes and the files that the model reads.
- **Limits:** when a window of 5 hours, a week or a month is used up, reviews wait.
  A review that has begun is always finished, so a window can be exceeded a little.
- **Batch API:** By default, automatic reviews for outside contributors use the Batch
  API at half the price. Every step of the model is a batch of its own, which mostly
  takes less than an hour and at most 24. Such a review therefore takes several hours.
  After a day the rest goes on without batches. `batch` takes `maintainers`,
  `collaborators` and `outside`, `batch: []` switches it off. `/program review` never
  waits for batches and also takes a review out of them. For a [whole
  repository](#review-of-a-whole-repository), you choose it when you start. Anthropic stores requests and
  answers of batches for 29 days.
- **List of known vulnerabilities:** if a pull request changes a `Cargo.lock`, or a whole repository
  has one, the service asks `codeload.github.com` for the list of [RustSec](https://rustsec.org) (0.7 MB). GitHub only
  sends it if it has changed, and learns nothing about your repository. A finding names packages from
  crates.io that the pull request adds or updates, for a whole repository all of them. If GitHub does not answer,
  the last copy counts, and the table of the analysers names its day. Packages that are only unmaintained are not reported.
  A pull request that changes nothing but `Cargo.lock` is compared, too, without the model and without cost.
  It only gets a review if there is something to report.
  The list lies in the volume `lists`, which has a folder for every tool that needs one. The containers of the
  reviews can only read it.
- **Containers of their own:** a review reads files of strangers, and so do the static analysers. Therefore each
  runs in a container without network, keys and data. A review asks the service for every file and every answer of the
  model. The analysers work in `checkers`, apart from the reviews. After each review and each analyser, all programs are
  ended and the folders emptied.
- **Restart:** an interrupted review goes on with the answers it already has.
- **Update:** `docker compose pull && docker compose up -d`. To stay on one version,
  write `CLAWDIGGER_VERSION=1.2.3` into the file `.env`. If your `compose.yml` has no container `engine-1` yet,
  see [Update from an earlier version](#update-from-an-earlier-version).
- **Backup:** everything is in the volume `data`, in the file `coordinator.sqlite3`. Before you copy it,
  run `docker compose stop service`, because the newest changes can still be in a second file until then.
  The copies of the repositories in the volume `mirrors` can be fetched again.
- **Licenses in the image:** the image of `engine-1` to `engine-4` and `checkers` contains shellcheck, hadolint and cppcheck under the
  GPL, version 3, and GHDL under version 2 or later. They are separate programs that the review starts.

## Update from an earlier version

This section is for you if your `compose.yml` has no container `engine-1` yet. The new version has other containers and a
database of its own, so it needs the new `compose.yml` once.

**Before:** the web page shows the version that runs. It has to be 0.43.0 or newer. If it is older, first take
[`compose.yml` of 0.52.2](https://github.com/the78mole/ClawDiggerTunnelVision/blob/v0.52.2/deploy/compose.yml), write
`CLAWDIGGER_VERSION=0.52.2` into `.env` and start that version once.

If the GitHub App is installed in several accounts, name them under [`github.accounts`](#several-accounts) first. Otherwise
their repositories are left out.

**Update:** if you have changed `compose.yml`, do the same in the new one. If `CLAWDIGGER_VERSION` stands in `.env`, delete
the line or enter the new version.

```sh
cp compose.yml compose.old.yml    # for the way back
curl -fsSLO https://raw.githubusercontent.com/the78mole/ClawDiggerTunnelVision/main/deploy/compose.yml
docker compose pull
docker compose up -d --remove-orphans
docker compose logs -f service
```

For an installation [from the source](#from-the-source), note the present commit with `git rev-parse HEAD`. Then `git pull` and
`deploy/install.sh` are enough.

**What is taken over:** at its first start, the service takes over all reviews, the costs and what you have chosen on the web
page, such as active and paused repositories. The kept numbers of accounts come along, too. The limits go on where they were. The log says how many jobs and dollars
it was. If GitHub does not answer, the service tries again every minute and begins nothing else before.

- A review of a pull request that waited or ran begins anew.
- A review of a whole repository that was not finished has to be ordered again.
- Repositories that the GitHub App does not reach any more are left out, also their costs. The log names them.

**What you have to do:**

- **Sign-in:** everybody signs in to the web page again. Without `web.sign_in` or `open_to_everyone: true` in `clawdigger.yml`, the
  page does not start, see [Web page](#web-page).
- **Access tokens:** create them again on the web page, and enter them in your programs.
- **Commands:** in the container `service`, they now begin with `/program` instead of `clawdigger`, and options have one dash, see
  [Start](#3-start).

Nothing else has to change in `clawdigger.yml`. The line `checkers` is not needed any more, but the way back needs it.

**The way back:** the service only reads the earlier database, `clawdigger.sqlite3` in the volume `data`, and never changes it. So
you can start the earlier version again:

```sh
cp compose.old.yml compose.yml    # and the earlier CLAWDIGGER_VERSION in .env, if there was one
docker compose up -d --remove-orphans
```

From the source: `git checkout COMMIT` with the commit that you have noted, then `deploy/install.sh`. What happened in between is missing
there, and costs in between do not count for its limits. The data is only taken over once: if you update again later, the
service goes on with its own database, without what the earlier version did in the meantime.

**Clean up:** once you are sure that you do not want to go back, you can delete what nobody uses any more. If one of the volumes does not
exist, Docker says so, and deletes the other.

```sh
docker volume rm clawdigger_tokens clawdigger_actions
docker compose exec service sh -c 'rm -rf /data/repositories /data/clawdigger.sqlite3*'
```
