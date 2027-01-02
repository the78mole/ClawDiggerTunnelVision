# How the installation works, and why it needs which permission

Deutsche Fassung: [how-it-works_de.md](how-it-works_de.md)

ClawDigger reviews pull requests on GitHub. It runs on your own computer and uses two helpers: Claude, a
language model of Anthropic, and static analysers, which are programs that search code for mistakes without running it.

All commands and settings are in the [installation guide](installation.md).

## What do I need?

- A computer with Docker and Docker Compose that is always on, and a browser on it for the setup.
- A GitHub account that may create apps and install them in your repositories.
- An [API key for Claude](https://platform.claude.com/settings/keys). Anthropic bills you for its use.

## What happens during the installation?

You start one script in the folder of the project:

```sh
deploy/install.sh
```

1. **It builds the program.** Docker puts everything that it needs into packages, called images. The largest
   has about 1.3 GB.
2. **It asks a few questions:**
   - Which repositories should be reviewed? Write them as `OWNER/NAME`.
   - Should reviews be written into the pull requests, or only be shown on the web page?
   - Which password should the web page have? The user name is `admin`.
   - What is your API key for Claude? You do not see it while you type.
   - Should it also work for other accounts, such as your organisations? If not, just press Enter.
   - Should it create the GitHub App now, or do you have one? For a new one: may ClawDigger also close its own
     conversations once a finding is fixed? If in doubt, say no.
3. **It creates the GitHub App with you.** The next section shows the clicks.
4. **It starts ClawDigger and checks everything.** The check costs nothing. After that, the web page is at
   <http://127.0.0.1:8080>, which only this computer can open.

Pull requests that are already open are left out, so the first start causes no large bill. Where reviews are written
into pull requests, the comment `@clawdigger review` starts one all the same. Write the name of your app in place of
`clawdigger`.

## What do I have to click?

1. Open <http://127.0.0.1:8090>. This small page comes from the script. Only your computer can reach it, and it
   ends once the app exists, or after an hour.
2. Press **Continue to GitHub**. GitHub shows a form in which the permissions are already filled in.
3. Confirm the name or choose another one, and create the app. GitHub hands its private key directly to the
   script, so you do not have to download or copy anything.
4. GitHub asks where to install the app. Choose **Only select repositories** and pick yours.

The script waits about ten minutes for this step. If you need longer, run `deploy/install.sh check` afterwards.

If you have an app already, enter its App ID and the path of its key file instead.

**Several accounts:** then the new app is public, because GitHub does not let other accounts install it otherwise. Install it
in each of them. Strangers can install it, too, but ClawDigger [does nothing for them](installation.md#several-accounts).

## Why a GitHub App?

A GitHub App is an account for a program. The other way would be a personal access token, a kind of password that
acts in your name. The app is better here:

- Its comments appear under its own name, not under yours.
- It works with passes that end after an hour.
- Only apps may write entries among the checks of a commit.

**Created is not installed.** A new app exists, but cannot open any of your private repositories or write anywhere. Only when you
*install* it in a repository does it get its permissions there. That is why you should select single repositories: with
*All repositories*, the app could also reach those that ClawDigger does not need, and every new one.

## Why does it need which permission?

| Permission | What for | Without it |
| --- | --- | --- |
| Metadata: read | Name and basic data of the repository. GitHub always requires it | Not possible |
| Contents: read | Read the code | No reviews |
| Contents: **write**, only if you said yes | Close its own conversations | You close them yourself |
| Pull requests: read and write | Read the change. Write the guide, the review and comments, and approve if you switch that on | Without writing, results only stand on the web page |
| Issues: read and write | Show 👀 on a command if GitHub refuses it otherwise, and write the review of a whole repository as an issue | The 👀 may be missing, and the result stays on the web page |
| Checks: read and write | Show the state of the review at the commit, and read the results of your tests before an approval | No such entry, and no approvals |
| Commit statuses: read | The same results from test systems that use the older way | No approvals in private repositories |

The new app gets this whole list, also if you only want to see reviews on the web page. You can take permissions away in
the settings of the app.

**Why would closing a conversation need write access to code?** GitHub has no smaller permission for it. ClawDigger uses
it for one more thing: if you activate another repository on the web page and let it write there, it proposes a missing
settings file, `.clawdigger.yml`, as a pull request. If you allow this, protect your main branch with a rule that
also holds for apps.

**Approvals are off at first.** If you [switch them on](installation.md#approve-pull-requests), fixed rules decide, not the
model.

## What runs on my computer?

ClawDigger consists of several containers. A container is a program in a closed box that only sees what you give it.

```mermaid
flowchart LR
    you["You, in the browser"] --> web["web: the web page"]
    web <-->|"results and orders"| service["service: plans and writes reviews"]
    service <-->|"files, findings, questions for Claude"| engines["engine-1 to engine-4: do the reviews, no network"]
    service <-->|"files, messages"| checkers["checkers: runs the analysers, no network"]
    service <-->|"asks for a pass, and asks Claude"| broker["broker: has the keys"]
    service <-->|"reads and writes with the pass"| github["GitHub"]
    broker -->|"gets the pass"| github
    broker <-->|"questions and answers"| claude["Claude at Anthropic"]
```

- **`service`** decides everything and is the only one with access to the database. The web page asks it, too.
- **`engine-1` to `engine-4`** do one review at a time each. They read the code. They get every file and
  every answer of Claude from `service`. Normally two of them work at the same time, and you can
  [change that](installation.md#several-reviews-at-once).
- **`checkers`** runs the static analysers for all reviews, one after the other.
- **`broker`** has the keys, see the next section.
- Two more containers only run if you want: `api` for [programs and language models](installation.md#api-and-mcp-server), and
  `webhook` for [messages from GitHub](installation.md#webhooks).

Once a minute, `service` asks GitHub for news. Therefore you do not have to open a port to the internet.

## Where are my keys?

Both keys are in the folder `deploy/secrets`, which git ignores. Only the user of the containers and the
administrator of your computer can read the files. Of the password for the web page, `deploy/clawdigger.yml` only has
a hash, a value from which it cannot simply be read back.

While ClawDigger runs, only the container `broker` has the two keys. `service` asks it for a pass, called a token. It lasts for
about an hour, and is good for one repository and one purpose, such as "read" or "write a comment".

## What happens with my code?

- **It goes to Anthropic in part:** the change, the description of the pull request and the files that the model reads to
  understand it.
- **It is never executed.** ClawDigger and the analysers only read it. That happens in a container without network and
  without keys, which is emptied after every review.
- **Results stay with you,** in a database on your computer, and on GitHub if you allowed that. Everybody who can read
  the repository can then read the reviews, too.

These measures make damage less likely and smaller. No software can promise complete security.

## Who can start something?

By default, ClawDigger only reviews pull requests of maintainers, which are people with the role *Maintain* or *Admin*. Only they
can give [commands](installation.md#commands-in-a-pull-request), such as `@clawdigger review`. Commands of others
are ignored. You can change both in `deploy/clawdigger.yml`. Whoever signs in to the web page can start reviews, too.

## What does it cost?

ClawDigger is free. You pay Anthropic for what Claude reads and writes. As a first guess, ClawDigger expects
about 0.70 dollars for a review with the default model, and 0.04 dollars more for every 100 changed lines. Later it uses
your own numbers.

| Limit | Default |
| --- | --- |
| 5 hours | 6 dollars |
| Week | 23 dollars |
| Month | 100 dollars |

When a limit is reached, new reviews wait. One that has begun is finished, so a limit can be exceeded a little.
The command `@clawdigger review force` ignores the limits. You can change them, and make them [hard](installation.md#limits): then
nothing goes beyond them. In any case, also set a limit for the key in the Claude Console.

## What can I do later?

```sh
deploy/install.sh          # again after a change, builds and restarts
deploy/install.sh check    # checks keys and permissions, costs nothing
deploy/install.sh keys     # enter another API key for Claude
deploy/install.sh limits   # change the limits for the cost
deploy/install.sh accounts # let it work for other accounts, too, such as an organisation
deploy/install.sh app      # create the GitHub App again, or use another one
```

If you change permissions on GitHub, you also have to accept them for the installation of the app. If you have an older
ClawDigger, first read [what an update takes over](installation.md#update-from-an-earlier-version).

Every repository can have settings of its own, in `.clawdigger.yml` or in the folder `.clawdigger`. There it can also keep
[its own review rules](installation.md#your-own-rules). Both only count once they are on the target branch, so a pull
request cannot change the rules for itself.

## How do I get rid of it?

1. Stop ClawDigger, and delete its data and images. **This also deletes all stored reviews:**

   ```sh
   cd deploy
   docker compose --profile '*' down --volumes --rmi all
   ```

2. In the same folder, delete the keys and settings. `sudo` is needed because the keys belong to the user of the containers:

   ```sh
   sudo rm -rf secrets web-secrets clawdigger.yml .env
   ```

3. Uninstall the app under [Installed GitHub Apps](https://github.com/settings/installations): *Configure*, *Uninstall*.
4. Delete the app under [GitHub Apps](https://github.com/settings/apps): *Edit*, *Advanced*, *Delete GitHub App*. For
   an organisation, both pages are in the settings of the organisation.
5. Delete the API key in the [Claude Console](https://platform.claude.com/settings/keys).

Then you can delete the folder of the project. Comments and reviews on GitHub stay there, and Docker may keep files from
building in its cache.
