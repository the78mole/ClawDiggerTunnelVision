"""The service: asks GitHub for pull requests, keeps a queue and works it off.

It writes to its own database, and comments to the repositories in ``publish`` or activated for that
on the web page.
"""

from __future__ import annotations

import contextlib
import json
import logging
import math
import secrets
import threading
import time
from collections.abc import Callable, Iterable, Mapping
from dataclasses import replace
from datetime import UTC, datetime
from functools import partial
from pathlib import Path
from typing import Any, Protocol

from clawdigger import (
    actions,
    analysers,
    approval,
    checkers,
    commands,
    guide,
    limits,
    mirror,
    output,
    publish,
    starter,
    vulnerabilities,
    whole,
)
from clawdigger.access import Token, Tokens, is_valid, spent_this_month
from clawdigger.actions import Action, Actions
from clawdigger.control import PUBLISH, QUIET, Control, Found, Repositories, Setup
from clawdigger.lists import Lists
from clawdigger.platform import (
    Approval,
    Conversation,
    Platform,
    PlatformError,
    Post,
    Pull,
    Remark,
    Spoken,
)
from clawdigger.provider import (
    BATCH_SHARE,
    Answer,
    AnthropicProvider,
    BatchProvider,
    BatchWaiting,
    Provider,
    ProviderError,
    Tool,
    Usage,
)
from clawdigger.publish import Entry
from clawdigger.review import Finding, readable, review
from clawdigger.settings import (
    DATA,
    REPO_FILE,
    REPO_FILES,
    ReviewSettings,
    Settings,
    SettingsError,
    for_repository,
    with_own_rules,
)
from clawdigger.snapshot import Snapshot, SnapshotError
from clawdigger.store import (
    CONFLICT,
    LIMIT,
    NOTE_MARK,
    WEB_PAGE,
    Job,
    Store,
    can_start_now,
)
from clawdigger.texts import Texts, translate
from clawdigger.vulnerabilities import Vulnerabilities
from clawdigger.wake import Wake

log = logging.getLogger("clawdigger")

#: Seconds until the next attempt after a failure.
RETRIES = (300, 1800, 7200, 21600)

#: Answers of GitHub about approvals that another try soon does not change.
REFUSED = (403, 404, 422)

#: Seconds between two questions whether a batch is finished.
BATCH_POLL = 30

#: Parts of a whole repository that wait for their batches side by side.
BATCH_PARTS = 8

#: Seconds that a part probably needs without batches. The first reviews of up to 3100 lines took 4 to 8 minutes.
PART_SECONDS = 600

#: Seconds between two looks for orders from the web page and for webhooks.
ORDER_POLL = 5

#: Seconds between two regular looks at a repository as long as webhooks arrive. GitHub does not repeat a lost one.
FALLBACK_POLL = 600

#: Seconds between two questions for the repositories of the GitHub App, and for the settings file of one that has none.
FIND_POLL = 600

#: Seconds after the last webhook from which the service relies on its own looks again.
WEBHOOKS_TRUSTED = 24 * 3600.0

#: Seconds until a review looks again whether the batches have left enough of a limit.
RESERVED_POLL = 600

#: Seconds until a review looks again whether the merge conflict is gone. A push ends the wait at once.
CONFLICT_POLL = 300

#: Seconds until GitHub is asked again if it does not know yet whether there is a conflict, and until that does not matter any more.
CONFLICT_UNKNOWN, CONFLICT_PATIENCE = 15, 120

#: Seconds until the settings of a repository are read again for approvals, and for the language of checks and answers.
SETTINGS_AGE = 600
#: Seconds between two signs of life of the queue.
SIGN_EVERY = 60

#: Seconds until the next attempt to show checks after GitHub refused them, usually for a missing permission.
CHECKS_PAUSE = 3600

#: Seconds ahead for which a program can plan a review, as on the web page.
PLANNED = 24 * 3600

#: Actions of access tokens stand in the place of a comment below this number, the starts from the web page above it.
ACTION_COMMENTS = -2**40

#: Seconds from which a pull request is told that its review waits for a limit.
LONG_WAIT = 900

#: Seconds until a review with batches goes on without them.
BATCH_PATIENCE = 24 * 3600.0


#: Reason of a job that ended because its pull request was merged or closed.
CLOSED = "the pull request is closed"

#: Reason of a job that ended because its repository is paused.
PAUSED = "the repository is paused"

#: Reason of a job that ended because its pull request has become a draft.
DRAFT = "the pull request is a draft"

#: Reason of a job that ended because its pull request has another commit now, which gets a job of its own.
MOVED = "the pull request has another commit now"

#: Reason of a review of a whole repository that a person has stopped.
STOPPED = "stopped on the web page"

#: Reason of a job that ended because somebody has deactivated its repository.
INACTIVE = "the repository is not active any more"

#: The same if the parts that had begun were not finished either.
ABORTED = "stopped at once on the web page"
NOT_CARRIED_OUT = ("ClawDigger is paused for this repository and has not carried out the command. "
                   "Write it again when the pause ends.")


class ComparisonError(Exception):
    """Nobody knows whether there is something to report. A later attempt can work."""


class NotReviewed(Exception):  # no error, but the reason why there is no review
    """The pull request gets no review. ``state`` is the state of the job."""

    def __init__(self, state: str, reason: str, over_limit: bool = False) -> None:
        super().__init__(reason)
        self.state = state
        self.over_limit = over_limit


class Aborted(Exception):  # no error, a person wants it
    """A person has stopped the review of a whole repository at once, while a part of it was running."""


class NewProvider(Protocol):
    """Gives the provider for a review. ``on_usage`` hears of the tokens of every call.

    With ``conversation`` the review uses batches, except if ``hurry`` is set.
    """

    def __call__(self, model: str, effort: str, on_usage: Callable[[Usage], None],
                 conversation: KeptConversation | None = None, hurry: bool = False) -> Provider: ...


class KeptConversation:
    """The conversation of a job or of one of its parts, which waits for the answer of a batch."""

    def __init__(self, store: Store, job: Job, part: int = 0) -> None:
        self._store, self._job, self._part = store, job, part

    def load(self) -> str | None:
        return self._store.conversation(self._job, self._part)

    def save(self, text: str | None) -> None:
        self._store.keep_conversation(self._job, text, self._part)

    def cancelled(self, batch: str) -> None:
        self._store.add_cancelled(self._job, batch)


class KeepingProvider:
    """Keeps every finished answer, so that an interrupted review continues where it stopped.

    @relation(REV-022, REV-025, scope=class)
    """

    def __init__(self, inner: Provider, store: Store, job: Job, part: int = 0) -> None:
        self.model = inner.model
        self._inner, self._store, self._job, self._part = inner, store, job, part
        self._step = 0

    def ask(self, system: str, material: str, task: str, tools: list[Tool], schema: dict[str, Any]) -> Answer:
        self._step += 1
        if kept := self._store.answer(self._job, self._step, self._part):
            return kept
        answer = self._inner.ask(system, material, task, tools, schema)
        self._store.keep_answer(self._job, self._step, answer, self._part)
        return answer


def new_provider(key: str | None) -> NewProvider:
    def create(model: str, effort: str, on_usage: Callable[[Usage], None],
               conversation: KeptConversation | None = None, hurry: bool = False) -> Provider:
        import anthropic
        client = anthropic.Anthropic(api_key=key, max_retries=5)
        if conversation:
            return BatchProvider(model, effort, conversation, hurry, client=client, on_usage=on_usage)
        return AnthropicProvider(model, effort, client=client, on_usage=on_usage)
    return create


class Service:
    """One object per thread, because the connection to the database belongs to a thread."""

    def __init__(
        self, settings: Settings, platform: Platform, store: Store, provider: NewProvider,
        clock: Callable[[], float] = time.time,
    ) -> None:
        self._settings = settings
        self._platform = platform
        self._store = store
        self._provider = provider
        self._clock = clock
        self._control = Control(settings.control)
        self._repositories = Repositories(settings, self._control)
        self._actions, self._tokens = Actions(settings.actions), Tokens(settings.tokens)
        self._find_at = 0.0
        self._leave_at: dict[str, float] = {}
        self._setup_at: dict[str, float] = {}
        self._wake = Wake(settings.wake)
        self._woken_at: dict[str, float] = {}
        self._look_at: dict[str, float] = {}
        self._told_wake = False
        self._settle_at = 0.0
        self._last_work = 0.0
        self._told_volume = False
        self._decided: dict[tuple[str, int], str] = {}  # what the log has said about approvals
        self._seen_heads: dict[tuple[str, int], str] = {}  # commits that the early look at approvals is done with
        self._unknown_since: dict[int, float] = {}  # jobs for which GitHub has not told yet whether there is a conflict
        self._checks_at: dict[str, float] = {}
        self._unmarked: dict[int, str] = {}  # texts for withdrawn approvals that GitHub did not take yet
        self._read: dict[str, tuple[ReviewSettings | None, float]] = {}
        self._reports: dict[tuple[int, int], list[analysers.Report]] = {}
        self._check = checkers.remote(settings.checkers) if settings.checkers else partial(analysers.check_here, lists=settings.lists)
        self._vulnerabilities = Vulnerabilities(Lists(settings.lists), self._check)

    # Finding and activating repositories ---------------------------------

    def update_repositories(self) -> None:
        """Follows what was activated and deactivated on the web page, brings the list there up to date, regularly and when
        a person asks for it, and proposes missing settings files.

        New ones are only shown. The service does nothing there until a person activates them.

        @relation(REV-085, REV-086, REV-087, REV-128, scope=function)
        """
        if not self._control.possible:
            return
        for repository, choice in self._control.deactivated().items():
            if (self._store.is_known(repository) and not self._repositories.is_fixed(repository)
                    and self._clock() >= self._leave_at.get(repository, 0)):
                self._leave(repository, choice)
        if self._control.is_searching or self._clock() >= self._find_at:
            self._find_at = self._clock() + FIND_POLL
            self._control.finish_search()  # first, or an error would repeat it every few seconds
            self._search()
        for repository in self._repositories.active():
            if self._clock() >= self._setup_at.get(repository, 0):
                self._setup_at[repository] = self._clock() + FIND_POLL
                try:
                    self._set_up(repository)
                except (PlatformError, KeyError, TypeError) as error:
                    log.warning("%s: %s is not looked for: %s", repository, REPO_FILE,
                                error if isinstance(error, PlatformError) else repr(error))

    def _search(self) -> None:
        before = self._control.found()
        try:
            branches = self._platform.installed()
        except (PlatformError, KeyError, TypeError) as error:
            text = str(error) if isinstance(error, PlatformError) else repr(error)
            log.error("the repositories of the GitHub App are not known: %s", text)
            self._control.keep_found(Found(before.at, before.branches, text))
            return
        if new := sorted(set(branches) - set(before.branches or {}) - set(self._repositories.active())):
            log.info("the GitHub App is installed in, but not active: %s", ", ".join(new))
        self._control.keep_found(Found(self._clock(), branches))

    def _leave(self, repository: str, choice: str) -> None:
        """What has begun is finished, but not written to GitHub any more. When the repository is activated again, it
        counts as new, so not everything that was opened in the meantime is reviewed at once.
        """
        whole_job = self._store.open_whole(repository)
        if whole_job and not self._store.whole_result(whole_job)["ended"]:
            self._carry_out(repository, f"stop {whole_job.id}")
        if not self._store.leave(repository, INACTIVE):
            return  # the next round looks again
        if choice == PUBLISH:
            try:  # or they would show for ever that a review waits
                self._show_checks(repository)
            except PlatformError as error:
                log.warning("%s: the checks are not finished: %s", repository, error)
                if not 400 <= error.status < 500 or error.status == 429:
                    self._leave_at[repository] = self._clock() + RETRIES[0]
                    return
        self._store.forget_repository(repository)
        log.info("%s: not active any more", repository)
        for known in (self._look_at, self._woken_at, self._setup_at):
            known.pop(repository, None)

    def _set_up(self, repository: str) -> None:
        """Looks for the settings file. If there is none, it opens a pull request for it, once.

        Only where a person has activated the repository with writing to GitHub. Otherwise the web page has a link.
        """
        before = self._control.setup(repository)
        texts = {path: self._platform.file(repository, path) for path in REPO_FILES}
        if found := [path for path in REPO_FILES if texts[path] is not None]:
            try:
                unknown = for_repository(self._settings, texts[found[0]], found[0]).unknown
            except SettingsError:  # the next review says so
                unknown = ()
            setup = Setup(exists=True, file="" if found[0] == REPO_FILE else found[0], overruled="".join(found[1:]),
                          unknown=unknown)
            if before != setup:
                if setup.overruled:
                    log.warning("%s: %s has no effect, because %s exists, too", repository, setup.overruled, found[0])
                for entry in unknown:
                    log.warning("%s: %s, line %d: left out, because this version does not know it: %s", repository, found[0],
                                *entry)
                self._control.keep_setup(repository, setup)
            return
        if before and (before.pull or before.removed):
            return
        setup = Setup(removed=before is not None and before.exists)
        if not setup.removed and not self._repositories.is_fixed(repository) and self._repositories.publishes(repository):
            try:
                setup = Setup(pull=self._platform.propose_file(repository, REPO_FILE, starter.TEXT, starter.BRANCH,
                                                               starter.TITLE, starter.BODY))
                log.info("%s: pull request for %s: %s", repository, REPO_FILE, setup.pull)
            except PlatformError as error:
                if not 400 <= error.status < 500 or error.status == 429:
                    raise  # the next look tries again
                setup = Setup(refused=str(error))
                if setup != before:
                    log.warning("%s: no pull request for %s: %s", repository, REPO_FILE, error)
        if setup != before:
            self._control.keep_setup(repository, setup)

    # Asking GitHub -------------------------------------------------------

    def poll(self) -> None:
        """The regular look at every repository. If webhooks arrive for one, GitHub is asked less often.

        @relation(REV-002, REV-123, scope=function)
        """
        for repository in self._repositories.active():
            paused = self._control.paused_since(repository) is not None  # no webhook tells the end of a pause
            self._look(repository, paused or self._clock() >= self._look_at.get(repository, 0))
        self._store.sign_of_life("poll", self._clock())

    def wake(self) -> None:
        """Looks at once at the repositories that a webhook has named.

        @relation(REV-002, REV-022, REV-123, scope=function)
        """
        active = self._repositories.active()
        with contextlib.suppress(OSError):  # reported below, as soon as a note matters
            self._wake.drop_others(active)
        for repository in active:
            try:
                named = self._wake.take(repository)
            except OSError as error:  # the note would stay there and start a look again and again
                if not self._told_wake:
                    log.error("webhooks have no effect, see the volume wake in compose.yml: %s", error)
                self._told_wake = True
                continue
            if named:
                self._woken_at[repository] = self._clock()
                # The regular look comes once more soon, in case the lists of GitHub were older than the webhook.
                self._look(repository, again=True)

    def _look(self, repository: str, ask: bool = True, again: bool = False) -> None:
        """Without ``ask``, only the checks follow the queue. With ``again``, the next look comes at the usual pace."""
        wait_until = self._look_at.pop(repository, None)  # after any failure, the next round asks again
        try:
            pulls = self._platform.open_pulls(repository) if ask else []
            if self._repositories.publishes(repository):
                self._take_back_old(repository, pulls)  # first, because the rest takes long or can fail
            settled = self._poll(repository, pulls) if ask else False
            if self._repositories.publishes(repository):
                if ask:
                    self._listen(repository)
                self._show_checks(repository)
                settled = self._follow(repository, pulls) and settled
                settled = self._approve(repository, pulls) and settled  # last, because a changed list counts
        except (PlatformError, KeyError, TypeError) as error:
            log.error("%s: %s", repository, error if isinstance(error, PlatformError) else repr(error))
            return
        if not ask and wait_until is not None:
            self._look_at[repository] = wait_until
        elif settled and not again and self._clock() - self._woken_at.get(repository, -math.inf) < WEBHOOKS_TRUSTED:
            self._look_at[repository] = self._clock() + FALLBACK_POLL

    def _poll(self, repository: str, pulls: list[Pull]) -> bool:
        """Gives whether nothing is left that only another look finds. @relation(REV-119, scope=function)"""
        now = self._clock()
        # @relation(REV-128, scope=range_start)
        if self._control.begins_anew(repository):
            self._store.forget_repository(repository)
        if not self._store.is_known(repository):
            # Otherwise the start would review everything that is open at once.
            for pull in pulls:
                latest = self._store.latest_job(repository, pull.number)
                if latest and latest.state in ("waiting", "running", "batch"):
                    continue  # has begun before the repository was deactivated, and is finished
                # With "requested" also if there was a review of this commit, before the repository was deactivated.
                self._store.add_job(repository, pull.number, pull.head, pull.base, pull.title, "", now=now,
                                    ready_at=now, state="before", reason="was open before the service started",
                                    requested=latest is not None)
            self._store.add_repository(repository, now)
            self._control.finish_first_look(repository)
            log.info("%s: %d open pull requests are left out", repository, len(pulls))
            return True
        # @relation(REV-128, scope=range_end)
        for job in self._store.drop_waiting(repository, [pull.number for pull in pulls], CLOSED):
            log.info("%s#%d: job %d skipped, %s", repository, job.number, job.id, CLOSED)
        paused = self._control.paused_since(repository) is not None
        settled = not paused
        for pull in pulls:
            latest = self._store.latest_job(repository, pull.number)
            if latest and latest.head != pull.head and latest.state in ("running", "batch"):
                settled = False
            # A review that runs is finished first. The next look then finds the push.
            again = [CLOSED, MOVED] if pull.draft else [CLOSED, MOVED, DRAFT]
            if not (paused or pull.draft or (latest and latest.requested)):
                again.append(PAUSED)
            if latest and latest.head == pull.head and latest.state == "skipped" and latest.reason in again:
                self._store.postpone(latest, now + 60 * self._settings.quiet_minutes, "")  # opened again, no draft or no pause any more
                continue
            if (pull.draft or (latest and latest.state in ("before", "running", "batch"))
                    or self._store.has_job(repository, pull.number, pull.head)):
                continue
            allowed, group = self._may_be_reviewed(repository, pull)
            reason = (f"{pull.author} is not allowed to start reviews" if not allowed else PAUSED if paused else "")
            added = self._add(repository, pull, state="skipped" if reason else "waiting", reason=reason,
                              ready_at=now + 60 * self._settings.quiet_minutes, author_group=group)
            # Once per pull request, and not again for every push.
            if reason == PAUSED and added and not (latest and latest.reason == PAUSED):
                self._tell_pause(added)
        return settled

    def _follow(self, repository: str, pulls: list[Pull]) -> bool:
        """Writes the list of findings again after somebody has closed or opened a conversation.

        GitHub does not say so in the list of pull requests, so every one with findings is asked for. This asks no model.

        A review that waits for further pushes comes sooner if every open finding has an answer. Gives whether nothing is
        left that only another look finds: no webhook tells of an answer.

        @relation(REV-054, REV-071, scope=function)
        """
        settled = True
        soon = self._clock() + 60 * self._settings.quiet_minutes_answered
        for pull in pulls:
            shown = self._store.last_list(repository, pull.number)
            if shown is None or shown["conversations"] == "{}":
                if (self._store.is_list_waiting(repository, pull.number)
                        and self._store.shorten(repository, pull.number, soon, answered=False)):
                    settled = False  # the answers can only be looked at once the list is written
                continue
            before = json.loads(shown["conversations"] or "null")
            talks = self._platform.conversations(repository, pull.number) if before else {}
            if before and self._store.shorten(repository, pull.number, soon, _answered(before, talks)):
                settled = False
            if before is None or before != _closed(before, talks):
                log.info("%s#%d: conversations were closed or opened, the list of findings is written again",
                         repository, pull.number)
                self._store.renew_post(shown["job"], self._clock())
        return settled

    def _take_back_old(self, repository: str, pulls: list[Pull]) -> None:
        """Takes back the approvals of earlier commits. GitHub is only asked about a commit that is new here.

        What fails here is left to ``_approve``, which looks at every approval again.

        @relation(REV-011, scope=function)
        """
        new = [pull for pull in pulls if self._seen_heads.get((repository, pull.number)) != pull.head]
        if not new or not self._may_have_approvals(self._last_read(repository)):
            return
        for pull in new:
            try:
                for item in self._own_approvals(repository, pull.number):
                    if item.stands and item.commit != pull.head:
                        self._withdraw(repository, pull.number, item, approval.NEW_PUSH)
            except PlatformError as error:
                log.warning("%s#%d: approvals of earlier commits stay for now: %s", repository, pull.number, error)
                if error.status not in REFUSED:
                    continue  # the next look tries again
            self._seen_heads[repository, pull.number] = pull.head

    def _own_approvals(self, repository: str, number: int) -> list[Approval]:
        own = self._platform.own_name()
        return [item for item in self._platform.approvals(repository, number) if item.author == own]

    @staticmethod
    def _may_have_approvals(settings: ReviewSettings | None) -> bool:
        """Also as long as the settings are not known or may forbid approvals, because then the old ones have to go."""
        return settings is None or (settings.enabled and (settings.approve or settings.only_people_approve))

    def _approve(self, repository: str, pulls: list[Pull]) -> bool:
        """Approves what needs nothing any more, and takes back approvals that do not hold any more.

        GitHub is asked for the approvals every time, so what a person did there and what an interruption left counts.
        Gives whether nothing is left that only another look finds: no webhook tells of the end of the checks.

        @relation(REV-011, REV-012, REV-088, scope=function)
        """
        if not pulls:
            return True
        settings = self._last_read(repository)
        if not self._may_have_approvals(settings):
            return True
        settled = True
        for pull in pulls:
            try:
                decision = self._approve_one(repository, pull, settings)
            except PlatformError as error:  # the others must not wait, one of them can have an old approval
                decision = approval.Decision("wait" if error.status not in REFUSED else "no",
                                             "GitHub gave no usable answer.", str(error))
            said = " ".join(filter(None, (pull.head[:12], decision.state, decision.reason, decision.detail)))
            if self._decided.get((repository, pull.number)) != said:
                self._decided[repository, pull.number] = said
                log.info("%s#%d: approval of %s", repository, pull.number, said)
            settled = settled and decision.state != "wait"
        return settled

    def _approve_one(self, repository: str, pull: Pull, settings: ReviewSettings | None) -> approval.Decision:
        """Without settings, only approvals of earlier commits go."""
        mine = self._own_approvals(repository, pull.number)
        here = [item for item in mine if item.commit == pull.head]
        # With the other mark, an earlier look was interrupted before it could dismiss it.
        standing = [item for item in here if item.stands and not item.text.startswith(approval.WITHDRAWN_MARK)]
        for item in mine:
            if item.stands and item not in standing:
                self._withdraw(repository, pull.number, item, approval.NEW_PUSH if item not in here else "")
        for item in here:
            if text := self._unmarked.get(item.id):
                self._platform.rewrite_review(repository, pull.number, item.id, text)
                del self._unmarked[item.id]
                return approval.Decision("wait", detail="The text of an approval was behind.")  # until it is read again
        if settings is None:
            return approval.Decision("no", detail="The settings of the repository cannot be read.")
        if not standing and self._control.paused_since(repository) is not None:
            return approval.Decision("no", PAUSED)
        decision = approval.decide(self._platform, repository, pull, self._store.written_review(repository, pull.number, pull.head),
                                   settings)
        if decision.state == "no":
            for item in standing:
                self._withdraw(repository, pull.number, item, decision.reason)
        elif decision.state == "yes" and not standing:
            if any(item.text.startswith(approval.MARK) for item in here):
                return approval.Decision("no", "A person has dismissed the approval of this commit.")
            text = self._texts(self._language(repository))(
                "No finding is open, all conversations are closed, and the checks are green. Fixed rules decide about this "
                "approval, but they rely on a review by a language model, which can be wrong.")
            self._platform.approve(repository, pull.number, pull.head, f"{approval.MARK}\n{text}")
        return decision

    def _withdraw(self, repository: str, number: int, item: Approval, reason: str) -> None:
        """The text comes first. Otherwise, after an interruption, it would look as if a person had dismissed the approval,
        and the commit would never get another one. It is also true if GitHub refuses to dismiss the approval.
        """
        t = self._texts(self._language(repository))
        if not item.text.startswith(approval.WITHDRAWN_MARK):
            shown = " ".join(t(part) for part in ("ClawDigger does not approve this any more.", reason) if part)
            text = f"{approval.WITHDRAWN_MARK}\n{shown}"
            try:
                self._platform.rewrite_review(repository, number, item.id, text)
            except PlatformError as error:  # taking it back matters more
                log.warning("%s#%d: the approval keeps its text for now: %s", repository, number, error)
                self._unmarked[item.id] = text
        self._platform.dismiss(repository, number, item.id,
                               " ".join(t(part) for part in ("The approval was taken back.", reason) if part))

    def _may_be_reviewed(self, repository: str, pull: Pull) -> tuple[bool, str]:
        """Also gives the group of the author, which decides about batches.

        @relation(REV-020, REV-031, scope=function)
        """
        settings = self._settings
        if self._control.is_blocked(settings.block, pull.author_id, pull.author):
            return False, ""
        named = self._control.is_listed(settings.allow, pull.author_id, pull.author)
        if not (named or settings.authors):
            return False, ""
        group = self._platform.group(repository, pull.author, pull.author_id)
        return named or group in settings.authors, group

    # Languages --------------------------------------------------------------

    def _language(self, repository: str) -> str:
        """The language of checks and answers."""
        return self._current(repository).language

    def _current(self, repository: str) -> ReviewSettings:
        """The settings outside of a review. Until the file was readable once, these are English and no approvals."""
        return self._last_read(repository) or ReviewSettings()

    def _last_read(self, repository: str) -> ReviewSettings | None:
        """The file of the default branch decides, as no job may have run yet. If it is not readable, the last one counts."""
        settings, until = self._read.get(repository, (None, 0.0))
        if self._clock() >= until:
            try:
                path, text = _first_file(lambda path: self._platform.file(repository, path))
                settings = for_repository(self._settings, text, path)
            except (PlatformError, SettingsError) as error:
                log.warning("%s: language and approvals stay as they are: %s", repository, error)
            self._read[repository] = settings, self._clock() + SETTINGS_AGE
        return settings

    def _texts(self, language: str, job: Job | None = None) -> Texts:
        """With a job, missing texts are translated, which counts for this job."""
        texts = Texts(language, self._store.texts(language))
        if job and texts.missing:
            model = self._settings.guide_model
            provider = self._provider(model, "medium",
                                      lambda usage: self._store.spend(job, model, usage, self._clock()))
            try:
                self._store.keep_texts(language, translate(provider, language, texts.missing))
            except ProviderError as error:
                log.warning("the fixed texts stay English instead of %s for now: %s", language, error)
            texts = Texts(language, self._store.texts(language))
        return texts

    # Commands in comments --------------------------------------------------

    def _listen(self, repository: str) -> None:
        """Carries out the commands in new comments. What was written before the first look does not count."""
        since = self._store.comments_until(repository)
        if not since:
            now = datetime.fromtimestamp(self._clock(), UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
            self._store.set_comments_until(repository, now)
            return
        own = self._platform.own_name()
        slug = own.removesuffix("[bot]")
        for comment in self._platform.spoken(repository, since):
            # What was changed later does not count either, or an old comment could start something.
            fresh = comment.number and comment.created == comment.updated and comment.author != own
            command = commands.parse(comment.text, slug) if fresh else None
            if command and not self._store.is_done(comment.id):
                answer, done = self._obey(repository, comment, command, slug)
                who = (str(command), comment.author) if done else ("", "")
                self._store.finish_command(comment.id, repository, comment.number, answer, self._clock(), *who)
            since = max(since, comment.updated)
        self._store.set_comments_until(repository, since)

    def _obey(self, repository: str, comment: Spoken, command: commands.Command, slug: str) -> tuple[str, bool]:
        """Gives the answer, and whether the command was carried out.

        People who may not write commands get no answer, or everybody could make the bot write.

        @relation(REV-009, REV-020, REV-027, REV-032, REV-043, REV-049, scope=function)
        """
        t = self._texts(self._language(repository))
        name = f"{repository}#{comment.number}"
        group = "" if self._control.is_blocked(
            self._settings.block, comment.author_id, comment.author) else self._platform.group(
            repository, comment.author, comment.author_id)
        if group not in self._settings.commands:
            log.info("%s: %s may not use commands: %s", name, comment.author, command)
            return "", False
        log.info("%s: %s asks for: %s", name, comment.author, command)
        try:
            self._platform.mark_seen(repository, comment.id)
        except PlatformError as error:  # only a sign, the command does not depend on it
            log.warning("%s: no reaction to the comment: %s", name, error)
        if self._control.paused_since(repository) is not None:
            return t(NOT_CARRIED_OUT), False
        if command.deep and group not in self._settings.deep:
            return t("You may not start a deep review here."), False
        try:
            if command.name == "review":
                job = self._store.job(self.request(repository, comment.number, command.force, command.deep,
                                                   comment.id))
                assert job is not None
                return t("The review of commit {} is ordered (job {}).", job.head[:12], job.id), True
            if command.name == "help":
                return _help(t, slug), True
            last = self._store.last_review(repository, comment.number)
            if last is None:
                return t("There is no review yet. Start one with `{}`.", f"@{slug} review"), False
            closed = self._close_all(repository, comment.number, t) if command.name == "resolve" else ""
            self._store.add_post(last, self._clock(), comment.id)  # also brings the list of findings up to date
            if command.name == "guide":
                self._store.forget_guide(last)
            return closed or t("The guide is written again."), True
        except PlatformError as error:
            if not 400 <= error.status < 500 or error.status == 429:
                raise  # the next look tries again
            log.warning("%s: %s: %s", name, command, error)
            return t("GitHub refused: {}", error.status), False

    def _close_all(self, repository: str, number: int, t: publish.Texts) -> str:
        own = self._platform.own_name()
        mine = {post.id for post in self._platform.remarks(repository, number) if post.author == own}
        count = 0
        for comment, talk in self._platform.conversations(repository, number).items():
            if comment in mine and not talk.closed:
                try:
                    self._platform.close_conversation(repository, talk.id)
                except PlatformError as error:
                    if error.status != 403:
                        raise
                    log.warning("%s#%d: %s", repository, number, error)
                    return t("The conversations stay open: {}.",
                             t('the GitHub App needs the permission "Contents: Read and write" for this'))
                count += 1
        return t("Closed conversations: {}.", count)

    def _tell(self, job: Job, text: str, *values: object, force: bool = False) -> None:
        """Writes into the pull request why there is no review, or not yet.

        ``force`` is for limits. The review of the next push meets the same limit, which is not told again.
        Who asks for a review always gets the answer.

        @relation(REV-051, scope=function)
        """
        if not self._repositories.publishes(job.repository):
            return
        if force:
            new = self._store.mark_told(job, text)  # also for a requested review, or the next push would repeat it
            if not (new or job.requested):
                return
        t = self._texts(self._language(job.repository))
        answer = t(text, *values)
        if force:
            slug = self._platform.own_name().removesuffix("[bot]")
            answer += f" {t('`{}` starts it all the same.', f'@{slug} {commands.Command('review', job.deep, True)}')}"
        self._store.add_note(job.repository, job.number, answer, self._clock())

    # Whole repositories ----------------------------------------------------

    def orders(self) -> None:
        """Carries out what a person has ordered on the web page.

        @relation(REV-052, scope=function)
        """
        for repository in self._repositories.active():
            if not (order := self._control.order(repository)):
                continue
            if not self._control.possible:  # the order would stay there and be carried out again and again
                if not self._told_volume:
                    log.error("orders from the web page wait, because the service cannot write to the volume control, "
                              "see compose.yml")
                self._told_volume = True
                return
            self._told_volume = False
            log.info("%s: order from the web page: %s", repository, order)
            try:
                self._carry_out(repository, order)
            except Exception as error:  # the person must see it, and the other repositories go on
                known = isinstance(error, (PlatformError, mirror.MirrorError, SnapshotError, NotReviewed))
                log.error("%s: %s", repository, error if known else repr(error), exc_info=not known)
                self._store.add_job(repository, 0, "", "", whole.TITLE, "", now=self._clock(), ready_at=self._clock(),
                                    state="failed", reason=f"{type(error).__name__}: {error}", requested=True,
                                    deep=order == "deep")
            self._control.finish_order(repository)

    def starts(self) -> None:
        """Starts the waiting reviews for which a person has pressed the button on the web page.

        This does the same as the command ``review``, so the limits hold here, too.

        @relation(REV-072, scope=function)
        """
        if not self._control.possible:  # as for orders: it would be carried out again and again
            return
        for number, person in sorted(self._control.starts().items()):
            self._control.finish_start(number)  # first, or an error would repeat it every few seconds
            job = self._store.job(number)
            if (job is None or not can_start_now(vars(job), self._clock())
                    or job.repository not in self._repositories.active()
                    or self._control.paused_since(job.repository) is not None):
                log.info("job %d is not started from the web page, because it does not wait any more or is paused", number)
                continue
            log.info("%s#%d: job %d is started from the web page", job.repository, job.number, number)
            by = -number  # in the place of a comment, whose numbers are positive
            try:
                self.request(job.repository, job.number, force=False, deep=job.deep, comment=by)
            except (PlatformError, KeyError, TypeError) as error:
                log.error("%s#%d: not started: %s", job.repository, job.number, error)
                continue
            self._store.finish_command(by, job.repository, job.number, "", self._clock(),
                                       str(commands.Command("review", job.deep)), person or WEB_PAGE)
            if self._repositories.publishes(job.repository):
                try:  # not only at the next look, by which a short review can be over and would get no entry
                    self._show_checks(job.repository)
                except (PlatformError, KeyError, TypeError) as error:
                    log.warning("%s#%d: not shown among the checks yet: %s", job.repository, job.number,
                                error if isinstance(error, PlatformError) else repr(error))

    # Actions of access tokens ----------------------------------------------

    def actions(self) -> None:
        """Carries out what programs have asked for over the API and the MCP server, each once.

        @relation(REV-099, scope=function)
        """
        for action in self._actions.waiting():
            if number := self._store.begin_action(action.id, action.token, action.way, self._clock()):
                state, answer, job = self._act_safely(action, ACTION_COMMENTS - number)
                self._store.finish_action(action.id, state, answer, job)
            else:  # the service ended in between, or cannot remove the file
                self._store.finish_action(action.id, "failed", "The service was interrupted. Look whether it has happened.")
            self._actions.finish(action)

    def _act_safely(self, action: Action, comment: int) -> tuple[str, str, int | None]:
        token = self._tokens.by_id(action.token)
        if token is None or not is_valid(token, self._settings, self._control, self._clock()):
            log.warning("action %s refused: the access token %s does not hold, or is not in the volume tokens, see compose.yml",
                        action.name, action.token)
            return "refused", "This access token does not hold any more, or the service cannot read it.", None
        what = f"{action.name} {action.repository}{f'#{action.number}' if action.number else ''}"
        who = f"access token {token.id} ({token.name})"
        try:
            answer, job = self._act(token, action, comment)
        except NotReviewed as decision:
            log.info("%s: %s refused, %s", who, what, decision)
            return "refused", str(decision), None
        except (PlatformError, mirror.MirrorError, SnapshotError) as error:
            log.error("%s: %s: %s", who, what, error)
            if isinstance(error, PlatformError) and 400 <= error.status < 500 and error.status != 429:
                return "refused", f"GitHub refused: {error.status}", None
            return "failed", "This did not work. The log of the service says why.", None
        except Exception:  # one action must not hold up the others
            log.exception("%s: %s", who, what)
            return "failed", "This did not work. The log of the service says why.", None
        log.info("%s: %s, %s", who, what, answer)
        return "done", answer, job

    def _act(self, token: Token, action: Action, comment: int) -> tuple[str, int | None]:
        """Answer and job. The rights are checked again, because only the service decides about money.

        @relation(REV-099, REV-100, scope=function)
        """
        def refuse(reason: str) -> NotReviewed:
            return NotReviewed("refused", reason)

        if reason := actions.refusal(token, action):
            raise refuse(reason)
        if action.name == actions.Name.SEARCH:
            self._control.search()
            return "The list of repositories is fetched from GitHub.", None
        job = self._store.job(action.number) if action.name in actions.ABOUT_A_JOB else None
        wanted = job.repository if job else action.repository
        active = self._repositories.active()
        repository = next((name for name in (*active, *self._repositories.inactive()) if name.lower() == wanted.lower()), "")
        if not repository or not token.rights.may_see(repository):
            raise refuse(actions.MISSING)
        if action.name == actions.Name.ACTIVATE:
            if repository in active:
                raise refuse("The repository is active already.")
            self._control.activate(repository, QUIET if action.quiet else PUBLISH)
            return "The repository is active.", None
        if repository not in active:
            raise refuse("The repository is not active.")
        if action.name == actions.Name.DEACTIVATE:
            if self._repositories.is_fixed(repository):
                raise refuse("The repository stands in the settings of the service, so it can only be paused.")
            self._control.deactivate(repository)
            return "The repository is not active any more.", None
        if action.name == actions.Name.PAUSE:
            self._control.pause(repository)
            return "The repository is paused.", None
        if action.name == actions.Name.RESUME:
            self._control.end_pause(repository)
            return "The repository is not paused.", None
        if action.name == actions.Name.ESTIMATE:
            return self._act_estimate(repository, action)
        if action.name == actions.Name.STOP:
            assert job is not None
            return self._act_stop(job, action)
        if self._control.paused_since(repository) is not None:
            raise refuse("The repository is paused.")
        if self._budget_left(token) <= 0:
            raise refuse("The budget of this access token is used up for this month.")
        if job and not job.number:
            return self._act_start_whole(token, job, action, comment)
        if job and not can_start_now(vars(job), self._clock()):
            raise refuse("This review does not wait for a start.")
        return self._act_review(token, repository, job.number if job else action.number, job.deep if job else action.deep, comment)

    def _act_review(self, token: Token, repository: str, number: int, deep: bool, comment: int) -> tuple[str, int]:
        job = self._store.job(self.request(repository, number, force=False, deep=deep, comment=comment, token=token.id))
        assert job is not None
        if job.comment != comment:
            return "This review waits or runs already.", job.id
        self._store.finish_command(comment, repository, number, "", self._clock(), str(commands.Command("review", deep)),
                                   f"token {token.name}")
        return f"The review of commit {job.head[:12]} is ordered.", job.id

    def _act_estimate(self, repository: str, action: Action) -> tuple[str, int]:
        job = self._store.open_whole(repository)
        if job and job.state != "offered":
            raise NotReviewed("refused", f"A review of the whole repository waits or runs already, see review {job.id}.")
        self._carry_out(repository, "deep" if action.deep else "standard")
        job = self._store.open_whole(repository)
        assert job is not None
        batch = job.estimate * BATCH_SHARE
        return f"The review will probably cost {job.estimate:.2f} $, or {batch:.2f} $ with the Batch API. It has not started.", job.id

    def _act_start_whole(self, token: Token, job: Job, action: Action, comment: int) -> tuple[str, int]:
        def refuse(reason: str) -> NotReviewed:
            return NotReviewed("refused", reason)

        now = self._clock()
        begin = max(now, action.start_at)
        if job.state != "offered":
            raise refuse("This review does not wait for a start.")
        if begin > now + PLANNED or (action.finish_by and not begin < action.finish_by <= begin + PLANNED):
            raise refuse("The times must lie within a day, and the end after the start.")
        if action.finish_by and not action.batch:
            raise refuse("finish_by is only for the Batch API.")
        dollars = job.estimate * (BATCH_SHARE if action.batch else 1)
        # As it was shown, so that nobody is refused for a fraction of a cent.
        if max(round(dollars, 2), 0.01) > action.max_dollars:
            raise refuse(f"The estimate of {dollars:.2f} $ is above max_dollars.")
        if dollars > (left := self._budget_left(token)):
            raise refuse(_over_budget(dollars, left))
        self._store.start_whole(job, begin, action.batch, action.finish_by or None, token.id, comment)
        self._store.finish_command(comment, job.repository, 0, "", now, "whole deep" if job.deep else "whole",
                                   f"token {token.name}")
        return f"The review is ordered and will probably cost {dollars:.2f} $.", job.id

    def _act_stop(self, job: Job, action: Action) -> tuple[str, int]:
        open_one = None if job.number else self._store.open_whole(job.repository)
        if open_one is None or open_one.id != job.id:
            raise NotReviewed("refused", "Only the review of a whole repository that waits or runs can be stopped.")
        at_once = action.at_once and job.state != "offered"
        self._carry_out(job.repository, f"{'abort' if at_once else 'stop'} {job.id}")
        return "The review is stopped. What is finished stays.", job.id

    def _budget_left(self, token: Token, besides: int = 0) -> float:
        """Without what the other open jobs of the token will probably still cost."""
        return (token.rights.budget - spent_this_month(token, self._settings, self._store, self._clock())
                - self._store.token_reserved(token.id, besides))

    def _check_budget(self, job: Job, dollars: float) -> None:
        """Before anything that costs money begins for an access token. What has begun is finished, as for the limits.

        @relation(REV-100, scope=function)
        """
        if not job.token:
            return
        token = self._tokens.by_id(job.token)
        if token is None or not is_valid(token, self._settings, self._control, self._clock()):
            raise NotReviewed("refused", "the access token that asked for it does not hold any more")
        way = self._store.way_of_action(ACTION_COMMENTS - (job.comment or 0))
        if not token.rights.may_see(job.repository) or not actions.may_write(token, way):
            raise NotReviewed("refused", "the access token that asked for it may not do that any more")
        if dollars > (left := self._budget_left(token, job.id) - self._store.reserved(job.id)):
            raise NotReviewed("refused", _over_budget(dollars, left))

    def _check_hurry(self, job: Job, number: str) -> None:
        """Whether the budget of the token is enough for the rest of a review that it takes over, without batches."""
        token = self._tokens.by_id(number)
        rest = max(0.0, job.estimate - self._store.cost(job)) / (1 if job.batch_since is None else BATCH_SHARE)
        if token and rest > (left := self._budget_left(token, job.id)):
            raise NotReviewed("refused", _over_budget(rest, left))

    def _carry_out(self, repository: str, order: str) -> None:
        now = self._clock()
        job = self._store.open_whole(repository)
        if order in ("standard", "deep"):
            if job and job.state != "offered":
                return  # one after the other
            if job:
                self._store.finish(job, "skipped", "replaced by a newer estimate")
            self._offer(repository, order == "deep")
            return
        if order == "continue":
            if job is None:  # otherwise the page was older than the state
                self._offer_rest(repository)
            return
        name, number, *more = order.split()
        if job is None or number != str(job.id):
            return  # the page was older than the state
        if name == "start" and job.state == "offered":
            at = max((float(word) for word in more if word.isdecimal()), default=now)
            by = next((float(word[3:]) for word in more if word.startswith("by=")), None)
            self._store.start_whole(job, max(now, at), "batch" in more, by)
        elif name == "abort" and job.state != "offered":
            self._store.abort_parts(job, now, ABORTED)
        elif name == "stop" and job.state == "offered":
            self._store.finish(job, "skipped", "not started")
        elif name == "stop" and self._store.whole_result(job)["batch"]:
            self._store.stop_parts(job, now, STOPPED)
        elif name == "stop":
            self._store.skip_parts(job, now, STOPPED)

    def _offer(self, repository: str, deep: bool) -> None:
        """Counts what there is to review. It only costs money after a person has seen the estimate."""
        head = self._platform.default_commit(repository)
        folder = self._mirror(repository, [head])
        settings = self._settings_of(folder, head)
        parts, left_out = whole.split(whole.snapshot(folder, head, settings), settings)
        if not parts:
            raise NotReviewed("failed", "there are only generated or ignored files and data")
        model = self._settings.deep_model if deep else settings.model
        dollars = sum(self._estimate_part(model, part.lines) for part in parts)
        self._store.offer(repository, head, whole.TITLE, deep, [(part.lines, part.files) for part in parts], left_out,
                          dollars, self._clock())

    def _offer_rest(self, repository: str) -> None:
        """The parts that the last review has left, of the same commit, so that all findings belong to one state.

        @relation(REV-103, scope=function)
        """
        before = self._store.unfinished_whole(repository)
        if before is None:
            return
        settings = self._settings_of(self._fetch(before), before.head)
        model = self._settings.deep_model if before.deep else settings.model
        parts = self._store.left_parts(before)
        self._store.offer(repository, before.head, whole.TITLE, before.deep, parts, self._store.left_out(before),
                          sum(self._estimate_part(model, lines) for lines, _ in parts), self._clock(), before.id)

    def _estimate_part(self, model: str, lines: int) -> float:
        """Of a part of a whole repository."""
        return limits.estimate_part(model, lines, self._store.earlier_parts(model))

    def _review_part(self, job: Job, name: str) -> None:
        """The next part of a whole repository, or the result if there is none left.

        @relation(REV-052, REV-120, scope=function)
        """
        if self._store.whole_result(job)["batch"] and self._store.parts(job)["open"]:
            self._review_in_batches(job, name)
            return
        part = self._store.next_part(job)
        now = self._clock()
        begun = self._store.answer(job, 1) is not None
        if part and not begun and not self._store.whole_result(job)["ended"] \
                and self._control.paused_since(job.repository) is not None:
            self._store.postpone(job, now + RESERVED_POLL, PAUSED)
            return
        if part is None and not self._store.parts(job)["done"]:
            ended = self._store.whole_result(job)["ended"]
            raise NotReviewed("skipped" if ended in (STOPPED, ABORTED) else "failed", ended)
        folder = self._fetch(job)
        stopped = self._store.whole_result(job)["ended"]  # only now, because the fetch takes a while
        if part and not begun and stopped:
            self._end_whole(job, "skipped", stopped)
            return
        settings = self._settings_of(folder, job.head)
        settings = replace(settings, model=self._settings.deep_model if job.deep else settings.model)
        texts = self._texts(settings.language, job)
        if part is None:
            self._finish_whole(job, name, whole.snapshot(folder, job.head, settings), settings, texts)
            return
        dollars = self._estimate_part(settings.model, part["lines"])
        if not begun:
            self._check_budget(job, dollars)
        spent = [*self._store.spent(), (now, self._store.reserved())]
        decision = limits.decide(limits.windows(self._settings.limits, spent, now), dollars, begun)
        if not decision.start:
            if decision.ready_at is None:
                raise NotReviewed("refused", decision.reason)
            log.info("%s: waits, %s", name, decision.reason)
            self._store.postpone(job, decision.ready_at, decision.reason)
            return
        log.info("%s: part %d with %s starts, %d lines, about %.2f $", name, part["number"], settings.model,
                 part["lines"], dollars)
        job = self._store.begin(job, settings.model, job.estimate, None)
        shown = whole.snapshot(folder, job.head, settings, json.loads(part["files"]))
        inner = self._new_inner(job, settings.model, settings.effort, True, can_abort=True)
        try:
            result = review(shown, KeepingProvider(inner, self._store, job), "", settings,
                            lambda chosen: analysers.run(chosen, check=self._check, packs=settings.rules), job.marker,
                            texts=texts)
        except Aborted:
            self._store.postpone(job, self._clock(), "", 0)
            return
        self._store.keep_part(job, part["number"], output.data(result), self._clock())

    def _review_in_batches(self, job: Job, name: str) -> None:
        """Gives one part its next step, so that pull requests come in between.

        A step can take an hour in a batch, and a part has many. So several parts wait for theirs side by side.

        @relation(REV-073, REV-075, REV-127, scope=function)
        """
        folder = self._fetch(job)
        settings = self._settings_of(folder, job.head)
        # The batches belong to the model they began with.
        model = job.model if job.batch_since is not None else self._settings.deep_model if job.deep else settings.model
        settings = replace(settings, model=model)
        now = self._clock()
        parts = self._store.open_parts(job)
        begun = [part for part in parts if part["begun"]]
        # Asked again for every part. If one was faster than expected, the others can stay in their batches for longer.
        finish_by = self._store.whole_result(job)["finish_by"]
        hurry = finish_by is not None and now + len(parts) * PART_SECONDS >= finish_by
        for part in begun:
            # The limits and the budget have only been checked for the price of batches. If the rest does not fit, it stays there.
            # A pause does not matter here, because what has begun is finished.
            direct = hurry and self._may_cost(job, self._estimate_part(model, part["lines"]) * (1 - BATCH_SHARE)).start
            if part["ready_at"] <= now and self._has_next_step(job, name, part, settings, direct):
                self._step_in_batches(job, name, part, settings, folder, direct)
                return
        waiting = [part for part in parts if not part["begun"]]
        if waiting and len(begun) < BATCH_PARTS:
            part = waiting[0]
            decision = self._may_begin(job, self._estimate_part(model, part["lines"]) * (1 if hurry else BATCH_SHARE))
            if decision.start:
                job = self._store.begin(job, model, job.estimate, now)
                if self._store.begin_part(job, part["number"]):
                    log.info("%s: part %d with %s starts %s, %d lines", name, part["number"], model,
                             "without batches, to be finished in time" if hurry else "in batches", part["lines"])
                    self._step_in_batches(job, name, part, settings, folder, hurry)
                else:  # stopped just now
                    self._store.postpone(job, now, "")
                return
            if not begun:
                if decision.ready_at is None:
                    raise NotReviewed("refused", decision.reason)
                log.info("%s: waits, %s", name, decision.reason)
                self._store.postpone(job, decision.ready_at, decision.reason)
                return
        self._store.postpone(job, now + BATCH_POLL, "")

    def _may_begin(self, job: Job, dollars: float) -> limits.Decision:
        if self._control.paused_since(job.repository) is not None:
            return limits.Decision(False, self._clock() + RESERVED_POLL, PAUSED)
        return self._may_cost(job, dollars)

    def _may_cost(self, job: Job, dollars: float) -> limits.Decision:
        """Whether that much fits into the budget of the access token, if there is one, and into the limits."""
        try:
            self._check_budget(job, dollars)
        except NotReviewed as decision:
            return limits.Decision(False, None, str(decision))
        return self._within_limits(dollars)

    def _within_limits(self, dollars: float) -> limits.Decision:
        now = self._clock()
        spent = [*self._store.spent(), (now, self._store.reserved())]
        return limits.decide(limits.windows(self._settings.limits, spent, now), dollars)

    def _has_next_step(self, job: Job, name: str, part: Mapping[str, Any], settings: ReviewSettings,
                       hurry: bool) -> bool:
        """Whether the batch of a part is finished, or it has none and is to be tried again. ``hurry`` takes it back."""
        inner = self._new_inner(job, settings.model, settings.effort, hurry, part["number"])
        try:
            if isinstance(inner, BatchProvider):
                inner.check()
        except BatchWaiting:
            return False
        except ProviderError as error:
            self._later_part(job, name, part, error)
            return False
        return True

    def _step_in_batches(self, job: Job, name: str, part: Mapping[str, Any], settings: ReviewSettings, folder: Path,
                         hurry: bool) -> None:
        """With ``hurry``, this is all that the part still needs."""
        number = part["number"]

        def analyse(chosen: Snapshot) -> list[analysers.Report]:
            """Only once, although the review runs through here again for every step."""
            if (job.id, number) not in self._reports:
                self._reports[job.id, number] = analysers.run(chosen, check=self._check, packs=settings.rules)
            return list(self._reports[job.id, number])

        try:
            shown = whole.snapshot(folder, job.head, settings, json.loads(part["files"]))
            inner = self._new_inner(job, settings.model, settings.effort, hurry, number, can_abort=True)
            result = review(shown, KeepingProvider(inner, self._store, job, number), "", settings, analyse, job.marker,
                            texts=self._texts(settings.language, job))
        except (BatchWaiting, Aborted):
            self._store.postpone(job, self._clock(), "", 0)
            return
        except Exception as error:  # noqa: BLE001 - logged there, and the other parts must go on
            self._later_part(job, name, part, error)
            self._store.postpone(job, self._clock(), "", 0)
        else:
            self._store.keep_part(job, number, output.data(result), self._clock())
            log.info("%s: part %d is finished", name, number)
        self._reports.pop((job.id, number), None)

    def _later_part(self, job: Job, name: str, part: Mapping[str, Any], error: Exception) -> None:
        """A part that fails for good also keeps those from beginning that have not begun yet."""
        known = isinstance(error, (PlatformError, ProviderError, SnapshotError))
        log.error("%s: part %d: %s", name, part["number"], error if known else repr(error), exc_info=not known)
        now = self._clock()
        if part["attempts"] < len(RETRIES):
            self._store.postpone_part(job, part["number"], now + RETRIES[part["attempts"]])
        else:
            self._store.stop_parts(job, now, f"{type(error).__name__}: {error}", failed=part["number"])

    def _finish_whole(self, job: Job, name: str, shown: Snapshot, settings: ReviewSettings, texts: Texts) -> None:
        self._store.give_up_parts(job)  # of a part that has sent its next batch while somebody stopped it at once
        earlier = [part for before in self._store.continued(job) for part in self._store.finished_parts(before)]
        result = whole.combine([*earlier, *self._store.finished_parts(job)], shown, settings, texts, self._vulnerabilities)
        data = whole.data(result, *self._store.parts_of_all(job), self._store.left_out(job),
                          self._store.whole_result(job)["ended"])
        self._store.keep_review(job, result.model, result.reviewed_lines, result.cost, data, output.markdown(result),
                                self._clock())
        if self._repositories.publishes(job.repository):
            self._store.add_post(job.id, self._clock())
        log.info("%s: %d findings, %.2f $, see job %d", name, len(result.findings), result.cost, job.id)

    def _publish_whole(self, job: Job, name: str) -> None:
        """Writes the issue, and before that the draft with the confidential findings.

        A review that goes on with an earlier one writes the same issue again. People may have changed the draft of the
        earlier one, so what is new gets a draft of its own.

        @relation(REV-053, REV-103, REV-121, scope=function)
        """
        data = self._whole_data(job)
        earlier = self._store.continued(job)
        t = self._texts(self._settings_of(self._fetch(job), job.head).language, job)
        before = self._store.whole_result(job)
        results = [*map(self._store.whole_result, earlier), before]
        title, mark = publish.whole_title(data, t), publish.whole_mark(before["mark"])
        repository = f"{self._settings.url}/{job.repository}"
        advisory = before["advisory"]
        refused = ""
        known = [publish.confidential_key(found) for one in earlier if self._store.whole_result(one)["advisory"]
                 for found in self._whole_data(one)["findings"] if publish.confidential(found)]
        secret = [found for found in data["findings"]
                  if publish.confidential(found) and publish.confidential_key(found) not in known]
        if not advisory and secret:
            text, severity = publish.whole_advisory(data | {"findings": secret}, mark, repository, t)
            try:
                advisory = self._platform.write_advisory(job.repository, title, text, mark, severity)
            except PlatformError as error:
                if not 400 <= error.status < 500 or error.status == 429:
                    raise
                refused = str(error)
                log.warning("%s: confidential findings only stand on the web page: %s", name, error)
            self._store.keep_advisory(job, advisory, refused)
        # If GitHub has refused the draft, only the web page has all of them.
        drafts = [] if refused else [one["advisory"] for one in results[:-1] if one["advisory"]] + [advisory] * bool(advisory)
        mark = publish.whole_mark(results[0]["mark"])
        issue = next((one["issue"] for one in reversed(results) if one["issue"]), 0)
        text = publish.whole_issue(data, mark, drafts, repository, t)
        self._store.keep_issue(job, self._platform.write_issue(job.repository, title, text, mark, issue))

    def _whole_data(self, job: Job) -> dict[str, Any]:
        review = self._store.review(job.id)
        assert review is not None
        return json.loads(review["data"])

    def _end_whole(self, job: Job, state: str, reason: str) -> None:
        """What is finished stays: the next look makes a review of these parts."""
        self._store.give_up_parts(job)
        if self._store.parts(job)["done"] and self._store.next_part(job):
            self._store.skip_parts(job, self._clock(), reason, begun=True)
            self._store.postpone(job, self._clock(), reason, 0)
        else:
            self._store.finish(job, state, reason)

    def _tell_pause(self, number: int) -> None:
        """@relation(REV-049, REV-119, scope=function)"""
        job = self._store.job(number)
        assert job is not None
        # Only automatic reviews are made up for. The others can belong to a closed pull request.
        self._tell(job, NOT_CARRIED_OUT if job.requested else
                   "ClawDigger is paused for this repository. When the pause ends, it looks at this pull request by itself.")

    def _show_checks(self, repository: str) -> None:
        """Brings the entries among the checks of the commits up to date with the queue.

        Only here and not at every change of a job. So an entry is right again after any interruption.

        @relation(REV-044, scope=function)
        """
        if self._clock() < self._checks_at.get(repository, 0):
            return
        for row in self._store.checks(repository):
            before = json.loads(row["shown"] or "{}")
            # What is finished keeps its language, or a new setting would write all old entries again.
            language = before.get("language", "English") if before.get("status") == "completed" else (
                self._language(repository))
            slug = self._platform.own_name().removesuffix("[bot]")
            # Both the command and the button only where they start the review.
            may = can_start_now(dict(row), self._clock()) and self._control.paused_since(repository) is None
            command = f"@{slug} {commands.Command('review', bool(row['deep']))}" if may else ""
            wanted = publish.check(dict(row), self._texts(language), self._clock(), command)
            shown = json.dumps(vars(wanted) | {"language": language}) if wanted else ""
            if wanted is None or json.loads(shown) == {"language": language} | before:
                continue
            address = f"{self._settings.url}/{repository}/pull/{row['number']}"
            if self._settings.web_address and may:
                address = f"{self._settings.web_address}/jobs/{row['id']}"
            try:
                run = self._platform.show_check(repository, row["head"], row["id"], row["run"], address, wanted)
            except PlatformError as error:
                if error.status not in (403, 404, 422):
                    raise  # the next look tries again
                log.warning("%s#%d: not shown among the checks: %s", repository, row["number"], error)
                if error.status == 403:
                    self._checks_at[repository] = self._clock() + CHECKS_PAUSE
                    return
                run = 0  # the commit is gone, for example after a forced push
            self._store.keep_check(row["id"], run, shown)

    def _write_note(self) -> bool:
        """After an interruption, an answer that already stands in the pull request is not written again.

        @relation(REV-022, scope=function)
        """
        note = self._store.next_note(self._clock())
        if note is None:
            return False
        if not self._repositories.publishes(note["repository"]):  # switched off since then
            self._store.remove_note(note["id"])
            return True
        try:
            mark, own = note["text"].split("\n", 1)[0], self._platform.own_name()
            # Answers from before version 7 of the database have no mark.
            if not mark.startswith(NOTE_MARK) or not any(
                    post.author == own and post.text.startswith(mark)
                    for post in self._platform.comments(note["repository"], note["number"])):
                self._platform.write_comment(note["repository"], note["number"], note["text"], None)
        except PlatformError as error:
            log.error("%s#%d: answer not written: %s", note["repository"], note["number"], error)
            if note["attempts"] < len(RETRIES):
                self._store.postpone_note(note["id"], self._clock() + RETRIES[note["attempts"]])
                return True
            self._store.forget_told(note["repository"], note["number"])  # nobody has read it
        self._store.remove_note(note["id"])
        return True

    def request(self, repository: str, number: int, force: bool, deep: bool = False,
                comment: int | None = None, token: str = "") -> int:
        """Adds a job by hand, also for a pull request that was already reviewed or merged.

        ``comment`` is the one with the command, if there is one, and ``token`` the access token whose budget pays.
        """
        if repository not in self._repositories.active():
            raise ValueError(f"{repository} is not in the list of repositories, and not activated on the web page")
        pull = self._platform.pull(repository, number)
        latest = self._store.latest_job(repository, number)
        if latest and latest.head == pull.head and latest.deep == deep:
            if token and self._store.can_hurry(latest):
                self._check_hurry(latest, token)
            if self._store.hurry(latest, self._clock(), comment, token):
                return latest.id  # goes on at once with what it has found so far
            if latest.state == "running" or (latest.state == "waiting" and latest.requested and latest.force >= force):
                return latest.id
        job = self._add(repository, pull, ready_at=self._clock(), requested=True, force=force, deep=deep,
                        comment=comment, token=token)
        assert job is not None  # only automatic jobs can be refused as duplicates
        return job

    def _add(self, repository: str, pull: Pull, **more: Any) -> int | None:
        # The target branch goes on. Its state of now belongs to the review, also if the
        # pull request is merged before a review starts that somebody asked for.
        target = self._platform.newest_commit(repository, pull.base_branch) if pull.open else pull.base
        job = self._store.add_job(repository, pull.number, pull.head, target, pull.title, pull.body,
                                  now=self._clock(), **more)
        if job:
            log.info("%s#%d: job %d %s", repository, pull.number, job, more.get("reason") or "added")
        return job

    # Working off the queue ------------------------------------------------

    def work(self) -> bool:
        """Takes one job from the queue. Gives ``False`` if none is ready."""
        if self._clock() - self._last_work >= SIGN_EVERY:  # every write lets the open web pages look for changes
            self._last_work = self._clock()
            self._store.sign_of_life("work", self._last_work)
        self._settle()
        if self._write_note() or self._publish_next():
            return True
        job = self._store.next_job(self._clock())
        if job is None:
            return False
        name = f"{job.repository}#{job.number}" if job.number else f"{job.repository} (whole)"
        try:
            (self._review if job.number else self._review_part)(job, name)
        except NotReviewed as decision:
            log.info("%s: %s, %s", name, decision.state, decision)
            if not job.number:
                self._end_whole(job, decision.state, str(decision))
                return True
            self._store.finish(job, decision.state, str(decision))
            if str(decision) == PAUSED:
                self._tell_pause(job.id)
            elif job.requested or decision.state == "refused":
                self._tell(job, "No review: {}.", publish.safe(str(decision)), force=decision.over_limit)
        except BatchWaiting:
            self._store.postpone(job, self._clock() + BATCH_POLL, "waits for the Batch API")
        except Exception as error:  # the queue must go on, whatever one job does
            known = isinstance(error, (ComparisonError, PlatformError, mirror.MirrorError, ProviderError, SnapshotError))
            log.error("%s: %s", name, error if known else repr(error), exc_info=not known)
            self._later(job, f"{type(error).__name__}: {error}")
        return True

    # Writing to GitHub ----------------------------------------------------

    def publish(self, number: int) -> None:
        """Writes a finished review once more, or one from before the repository was in ``publish``."""
        job = self._store.job(number)
        if job is None or self._store.review(number) is None:
            raise ValueError(f"job {number} has no review")
        if not self._repositories.publishes(job.repository):
            raise ValueError(f"{job.repository} is not in the setting publish")
        if self._store.has_newer_post(job):
            raise ValueError(f"a newer review of {job.repository}#{job.number} stands there already")
        self._store.add_post(number, self._clock())

    def _publish_next(self) -> bool:
        """Failures do not touch the review, which stays in the database.

        @relation(REV-005, REV-006, REV-007, scope=function)
        """
        post = self._store.next_post(self._clock())
        if post is None:
            return False
        job = self._store.job(post["job"])
        assert job is not None
        job = replace(job, comment=post["comment"])  # a command to write again is not the one that asked for the review
        name = f"{job.repository}#{job.number}"
        if not self._repositories.publishes(job.repository):
            self._store.finish_post(job.id, "off", "the repository is not in the setting publish")
        elif self._store.has_newer_post(job):
            self._store.finish_post(job.id, "superseded", "a newer review replaced it")
        else:
            try:
                (self._publish if job.number else self._publish_whole)(job, name)
            except Exception as error:  # the queue must go on, whatever one job does
                known = isinstance(error, (PlatformError, mirror.MirrorError, SnapshotError))
                log.error("%s: not written: %s", name, error if known else repr(error), exc_info=not known)
                if post["attempts"] >= len(RETRIES):
                    self._store.finish_post(job.id, "failed", str(error))
                else:
                    self._store.postpone_post(job.id, self._clock() + RETRIES[post["attempts"]], str(error))
            else:
                self._store.finish_post(job.id, "done")
                log.info("%s: the review of job %d is written", name, job.id)
        return True

    def _publish(self, job: Job, name: str) -> None:
        """After an interruption, what already stands in the pull request is not written again."""
        review = self._store.review(job.id)
        assert review is not None
        data = json.loads(review["data"])
        folder = self._fetch(job)
        settings = self._settings_of(folder, job.target)
        t = self._texts(settings.language, job)
        described = self._guide(job, name, folder, data, settings)
        own = self._platform.own_name()
        written = self._store.last_written(job)
        fixed = self._store.earlier_fixed(job)
        conversations = self._conversations(job, name)

        def found() -> list[Entry]:
            placed = [post for post in self._platform.remarks(job.repository, job.number) if post.author == own]
            return publish.entries(data, job.id, fixed, placed, conversations, written)

        def reviews() -> list[Post]:
            return [post for post in self._platform.reviews(job.repository, job.number)
                    if post.author == own and post.text.startswith(publish.REVIEW_MARK)]

        shown, standing = found(), reviews()
        guides = [post.id for post in self._platform.comments(job.repository, job.number)
                  if post.author == own and post.text.startswith(publish.GUIDE_MARK)]
        self._platform.write_comment(job.repository, job.number,
                                     publish.guide(data, described, t, shown, settings.overruled, settings.unknown),
                                     guides[0] if guides else None)
        if publish.new_findings(data, written) and not any(
                post.text.startswith(publish.review_mark(job.id)) for post in standing):
            self._write_review(job, name, data, found, written, t)
            shown, standing = found(), reviews()
        self._mark_fixed(job, name, shown, conversations, t)
        self._refresh(job, name, standing, publish.overview(data, shown, self._address(job), t), t)
        pending = [entry for entry in shown if entry.pending]
        self._store.keep_verdict(job, publish.result(pending), len(pending))
        # What is fixed looks the same in the list, whatever happens to its conversation.
        self._store.keep_conversations(job, _closed(
            (str(entry.remark.id) for entry in shown if entry.remark and entry.state != "fixed"), conversations))

    def _address(self, job: Job) -> str:
        return f"{self._settings.url}/{job.repository}/pull/{job.number}"

    def _conversations(self, job: Job, name: str) -> dict[int, Conversation]:
        try:
            return self._platform.conversations(job.repository, job.number)
        except PlatformError as error:
            log.warning("%s: it is not known which conversations are closed: %s", name, error)
            return {}

    def _mark_fixed(self, job: Job, name: str, shown: list[Entry], conversations: dict[int, Conversation],
                    t: Texts) -> None:
        """Also makes up for what an earlier attempt could not do. What a person has opened again stays open.

        Without the right to close conversations, the note in the comment has to do.

        @relation(REV-005, REV-041, REV-118, scope=function)
        """
        may_close = True
        for entry in shown:
            if entry.state != "fixed" or not entry.remark:
                continue
            noted = entry.remark.text.startswith(publish.FIXED_MARK)
            if noted and publish.CLOSED_MARK in entry.remark.text:
                continue
            talk = conversations.get(entry.remark.id)
            closed = talk is not None and talk.closed
            if not noted:  # first, or a failure below would leave a closed conversation without a reason
                self._platform.rewrite_remark(job.repository, entry.remark.id, publish.remark(entry, t, closed))
            if talk and not closed and may_close:
                try:
                    self._platform.close_conversation(job.repository, talk.id)
                except PlatformError as error:
                    if error.status != 403:
                        raise
                    log.warning("%s: %s", name, error)
                    may_close = False
                else:
                    noted = closed = True
            if noted and closed:
                self._platform.rewrite_remark(job.repository, entry.remark.id, publish.remark(entry, t, True))

    def _write_review(self, job: Job, name: str, data: dict[str, Any], found: Callable[[], list[Entry]],
                      written: int, t: Texts) -> None:
        mark = publish.review_mark(job.id)
        shown = found()
        try:
            visible = self._platform.visible_lines(job.repository, job.target, job.head)
            if self._write_file_remarks(job, name, publish.file_remarks(
                    data, job.id, visible, shown, written, f"{self._settings.url}/{job.repository}", t)):
                shown = found()  # with their addresses
            remarks = publish.new_remarks(data, job.id, visible, shown, written, t)
            text = publish.overview(data, shown, self._address(job), t, remarks)
            self._platform.write_review(job.repository, job.number, job.head, f"{mark}\n{text}", remarks)
        except PlatformError as error:
            if error.status not in (404, 422):
                raise
            # GitHub does not know or refuses a commit that a forced push has removed. Then everything goes
            # into the text.
            log.warning("%s: %s, the remarks go into the text", name, error)
            text = publish.overview(data, shown, self._address(job), t)
            self._platform.write_review(job.repository, job.number, None, f"{mark}\n{text}", [])

    def _write_file_remarks(self, job: Job, name: str, remarks: list[Remark]) -> bool:
        """What GitHub refuses goes into the text of the review."""
        for remark in remarks:
            try:
                self._platform.write_file_remark(job.repository, job.number, job.head, remark)
            except PlatformError as error:
                if error.status not in (404, 422):
                    raise
                log.warning("%s: no comment on %s: %s", name, remark.path, error)
        return bool(remarks)

    def _refresh(self, job: Job, name: str, standing: list[Post], text: str, t: Texts) -> None:
        """The newest review shows the state of now, also if this job found nothing new. The others point to it."""
        if not standing:
            return
        newest = max(standing, key=lambda post: post.id)
        pointer = publish.replaced(f"{self._address(job)}#pullrequestreview-{newest.id}", t)
        for post in standing:
            wanted = f"{post.text.splitlines()[0]}\n{text if post is newest else pointer}"
            if post.text.replace("\r\n", "\n").strip() == wanted.strip():
                continue
            try:
                self._platform.rewrite_review(job.repository, job.number, post.id, wanted)
            except PlatformError as error:
                if error.status not in (403, 404, 422):
                    raise
                log.warning("%s: the list of findings is not up to date: %s", name, error)

    def _guide(self, job: Job, name: str, folder: Path, data: Mapping[str, Any], settings: ReviewSettings) -> dict[str, Any] | None:
        post = self._store.post(job.id)
        if post and post["guide"]:
            return json.loads(post["guide"])
        ordered = post is not None and post["guide"] == ""  # by a command, see forget_guide
        snapshot = Snapshot.open(folder, data["base"], job.head, settings.ignore)
        # Without the model, the last description still fits the code. An order needs something to describe.
        if not data["usage"]["calls"] and not (ordered and snapshot.touched_files):
            before = self._store.earlier_review(job)
            last = self._store.post(before["job"]) if before else None
            found = (json.loads(last["guide"]) if last and last["guide"] else None) or {
                "summary": self._texts(settings.language, job)(
                    "Only generated files or data are new. So only the packages were compared, without the model."),
                "parts": [], "cut": False}
            found |= {"model": data["model"], "dollars": 0.0, "usage": {}}
            self._store.keep_guide(job, found)
            return found
        model = self._settings.guide_model
        provider = self._provider(model, "medium",
                                  lambda usage: self._store.spend(job, model, usage, self._clock()))
        try:
            change = readable(snapshot, settings)
            found = guide.ask(provider, change, f"{job.title}\n\n{job.description}", settings.language, secrets.token_hex(8))
        except ProviderError as error:
            log.warning("%s: no description of the change: %s", name, error)
            found = None
        self._store.keep_guide(job, found)
        return found

    def _settle(self) -> None:
        """Counts what cancelled batches cost all the same."""
        if self._clock() < self._settle_at:
            return
        self._settle_at = self._clock() + BATCH_POLL
        for batch, job in self._store.cancelled():
            inner = self._new_inner(job, job.model, "medium", hurry=True)
            try:
                if isinstance(inner, BatchProvider) and inner.settle(batch):
                    self._store.remove_cancelled(batch)
            except ProviderError as error:
                log.warning("batch %s: %s", batch, error)

    def _new_inner(self, job: Job, model: str, effort: str, hurry: bool, part: int = 0,
                   can_abort: bool = False) -> Provider:
        """With ``can_abort``, no request goes out any more once somebody has stopped the review at once. An answer that
        the model is just writing is paid anyway.

        @relation(REV-076, scope=function)
        """
        def on_usage(usage: Usage) -> None:
            self._store.spend(job, model, usage, self._clock())

        def check() -> None:
            if not self._store.parts(job)["open"]:
                raise Aborted

        kept = () if job.batch_since is None else (KeptConversation(self._store, job, part), hurry)
        provider = self._provider(model, effort, on_usage, *kept)
        if can_abort:
            provider.before_request = check
        return provider

    def _later(self, job: Job, reason: str) -> None:
        if job.attempts >= len(RETRIES) and not job.number:
            self._end_whole(job, "failed", reason)
        elif job.attempts >= len(RETRIES):
            self._store.finish(job, "failed", reason)
            if job.requested:
                self._tell(job, "No review: {}.", publish.safe(reason.partition(":")[0]))  # the rest is in the log
        else:
            self._store.postpone(job, self._clock() + RETRIES[job.attempts], reason, job.attempts + 1)

    def _fetch(self, job: Job) -> Path:
        return self._mirror(job.repository, [job.target, job.head])

    def _mirror(self, repository: str, commits: list[str]) -> Path:
        return mirror.fetch(self._settings.data / "repositories" / f"{repository}.git",
                            self._platform.access(repository), commits)

    def _review(self, job: Job, name: str) -> None:
        # A review that has begun is always finished, whatever it costs.
        begun = job.batch_since is not None or self._store.answer(job, 1) is not None
        # Asked again here, because after a pause of the service the queue is older than the last look.
        pull = None if job.requested or begun else self._platform.pull(job.repository, job.number)
        if pull and not pull.open:
            raise NotReviewed("skipped", CLOSED)
        if not begun and self._control.paused_since(job.repository) is not None:
            raise NotReviewed("skipped", PAUSED)
        # A long wait can be over before the next look at GitHub has found a push.
        if pull and pull.head != job.head:
            raise NotReviewed("skipped", MOVED)
        if pull and pull.draft:
            raise NotReviewed("skipped", DRAFT)
        if pull:  # the target branch can have gone on, or be another one now
            job = self._store.renew(job, self._platform.newest_commit(job.repository, pull.base_branch), pull.title, pull.body)
        folder = self._fetch(job)
        settings = self._settings_of(folder, job.target)
        if job.deep:
            settings = replace(settings, model=self._settings.deep_model)
        if job.batch_since is not None:  # its batch belongs to the model it began with
            settings = replace(settings, model=job.model)
        base = mirror.merge_base(folder, job.target, job.head)
        since, earlier, look_again = self._earlier(job, folder, base)
        snapshot = Snapshot.open(folder, base, job.head, settings.ignore, since)
        last = self._store.earlier_review(job)
        self._store.keep_unread(job, snapshot.unread_files(json.loads(last["unread"] or "[]") if last else []))
        if since and not snapshot.touched_files:  # for example only the target branch was merged
            self._store.keep_base(job, base)
        if not (settings.after_push or job.requested) and last:
            raise NotReviewed("skipped", "reviews after a push are switched off")
        # What counts for the model. Packages are compared without it.
        counting = replace(snapshot, ignore=(*settings.ignore, *DATA))
        moved = [finding for finding in earlier if finding.path in snapshot.moved_files] if since else []
        from_lists = [finding for finding in moved if finding.search == 0 and finding.analyser in analysers.WITH_LIST]
        free = not counting.touched_files and from_lists == moved and bool(moved or vulnerabilities.concerns(snapshot))
        if free:
            snapshot, look_again = counting, False  # the other findings stay as they are
        elif not counting.touched_files and not moved:
            raise NotReviewed("skipped", "only generated or ignored files and data" if not since else
                              "nothing new since the last review, except generated or ignored files and data")
        if pull and self._waits_for_merge(job, pull, name):  # last, so it promises no review that would be skipped
            return
        if job.reason == CONFLICT:
            job = self._store.forget_reason(job)
        lines = readable(snapshot, settings).size
        dollars = limits.estimate(settings.model, lines, self._store.earlier_reviews(settings.model))
        if free:
            dollars = 0.0
        batch = not free and not begun and not job.requested and job.author_group in settings.batch
        if batch:
            dollars *= BATCH_SHARE
        if not begun:
            try:
                self._check_budget(job, dollars)
            except NotReviewed:
                self._store.bring_back(job)
                raise
        now = self._clock()
        spent = self._store.spent()
        decision = limits.decide(limits.windows(self._settings.limits, spent, now), dollars, job.force or begun)
        if decision.start and not (job.force or begun) and (reserved := self._store.reserved()):
            windows = limits.windows(self._settings.limits, [*spent, (now, reserved)], now)
            if not limits.decide(windows, dollars).start:
                decision = limits.Decision(False, now + RESERVED_POLL, "reviews in batches may need the rest of a limit")
        if not decision.start:
            if decision.ready_at is None:
                raise NotReviewed("refused", decision.reason, over_limit=True)
            if not job.reason and decision.ready_at - now > LONG_WAIT:
                self._tell(job, "The review waits about {} h: {}.", math.ceil((decision.ready_at - now) / 3600),
                           decision.reason, force=True)
            log.info("%s: waits, %s", name, decision.reason)
            self._store.postpone(job, decision.ready_at, LIMIT + decision.reason)
            return
        if not begun:
            log.info("%s: review with %s starts%s, %d lines, about %.2f $", name, settings.model,
                     " in batches" if batch else "", lines, dollars)
        job = self._store.begin(job, settings.model, dollars, now if batch else None)
        hurry = job.requested or (job.batch_since is not None and now - job.batch_since > BATCH_PATIENCE)
        inner = self._new_inner(job, settings.model, settings.effort, hurry)
        if isinstance(inner, BatchProvider):
            inner.check()  # before the analysers run again
        result = review(snapshot, KeepingProvider(inner, self._store, job), f"{job.title}\n\n{job.description}",
                        settings, lambda shown: analysers.run(shown, check=self._check, packs=settings.rules),
                        job.marker, earlier, look_again, self._texts(settings.language, job),
                        lambda progress: self._store.keep_progress(job, progress), self._vulnerabilities)
        if free and not result.fixed and all(finding.origin for finding in result.findings):  # there is nothing new to say
            compared = [report for report in result.reports if report.tool in analysers.WITH_LIST]
            states = "".join(f", {report.tool}: {report.state}" for report in compared)
            if any(report.failed for report in compared):
                raise ComparisonError(f"the packages were not compared{states}")
            raise NotReviewed("skipped", "only generated or ignored files and data" + states)
        self._store.keep_review(job, result.model, result.reviewed_lines, result.cost, output.data(result),
                                output.markdown(result), self._clock(), self._repositories.publishes(job.repository))
        log.info("%s: %d findings, %.2f $, see job %d", name, len(result.findings), result.cost, job.id)

    def _waits_for_merge(self, job: Job, pull: Pull, name: str) -> bool:
        """Puts the review off while there is a merge conflict. Its solution would need another review.

        A push replaces the job. But a conflict can also end without one, when the target branch changes.

        @relation(REV-089, scope=function)
        """
        now = self._clock()
        if pull.conflict is None and now - self._unknown_since.setdefault(job.id, now) < CONFLICT_PATIENCE:
            self._store.postpone(job, now + CONFLICT_UNKNOWN, job.reason)
            return True
        self._unknown_since.pop(job.id, None)
        if not pull.conflict:
            return False
        if job.reason != CONFLICT:
            log.info("%s: waits, %s", name, CONFLICT)
        self._store.postpone(job, now + CONFLICT_POLL, CONFLICT, 0)  # errors on different days do not add up
        return True

    def _earlier(self, job: Job, folder: Path, base: str) -> tuple[str, list[Finding], bool]:
        """Commit and open findings of the last review of the pull request, and whether they can be fixed by now.

        @relation(REV-005, scope=function)
        """
        row = self._store.earlier_review(job)
        if row is None:
            return "", [], False
        data = json.loads(row["data"])
        found = [Finding.stored(item) for item in data["findings"]]
        found = [finding if finding.origin else replace(finding, origin={
            "job": row["job"], "number": number, "path": finding.path, "line": finding.line})
            for number, finding in enumerate(found)]
        new = data["head"] != job.head
        # The whole change is read again if a person asks for the same commit or a deep review, or if the old
        # commit is lost, for example with a new folder for the data. Also if the change now begins earlier, because the
        # pull request got another target branch: then it has commits that no review has read.
        known = new and not job.deep and mirror.has(folder, data["head"]) and (
            data["base"] == base or mirror.merge_base(folder, data["base"], base) == data["base"])
        return data["head"] if known else "", found, new

    def _settings_of(self, folder: Path, commit: str) -> ReviewSettings:
        """@relation(REV-018, REV-105, REV-106, REV-112, scope=function)"""
        target = Snapshot.open(folder, commit, commit)

        def read(path: str) -> str | None:
            try:
                return target.content(path).decode() if path in target.tree else None
            except UnicodeDecodeError as error:
                raise SettingsError(f"{path}: the file is not UTF-8") from error

        try:
            file, text = _first_file(read)
            settings = for_repository(self._settings, text, file)
            if not settings.enabled:
                raise NotReviewed("skipped", f"switched off in {file}")
            settings = with_own_rules(settings, read)
        except (SettingsError, SnapshotError) as error:
            raise NotReviewed("refused", str(error)) from error
        return replace(settings, overruled="".join(path for path in REPO_FILES if path != file and path in target.tree)
                       if text is not None else "")


def _first_file(read: Callable[[str], str | None]) -> tuple[str, str | None]:
    """Name and text of the settings file that counts.

    @relation(REV-106, scope=function)
    """
    for path in REPO_FILES:
        if (text := read(path)) is not None:
            return path, text
    return REPO_FILE, None


def _over_budget(dollars: float, left: float) -> str:
    return (f"the estimate of {dollars:.2f} $ is above the {max(0.0, left):.2f} $ that are left in the budget of the access "
            "token")


def _closed(comments: Iterable[str], conversations: dict[int, Conversation]) -> dict[str, bool]:
    """Whether the conversations of these comments are closed. Keys of JSON are texts."""
    return {comment: int(comment) in conversations and conversations[int(comment)].closed for comment in comments}


def _answered(comments: Iterable[str], conversations: dict[int, Conversation]) -> bool:
    """Whether somebody has replied in each of these conversations or closed it. This service never replies there.

    A comment that was deleted has no conversation any more and does not count. If none is left, nothing was answered.
    """
    talks = [conversations[int(comment)] for comment in comments if int(comment) in conversations]
    return bool(talks) and all(talk.closed or talk.answered for talk in talks)


def _help(t: publish.Texts, slug: str) -> str:
    lines = [("review", "review what is new"), ("review deep", "the whole change again with the better model"),
             ("review force", "also beyond the limits"), ("guide", "write the guide again"),
             ("resolve", "close all conversations of this bot")]
    return "\n".join([t("Commands, each at the beginning of a line:"), "",
                      *(f"- `@{slug} {command}`: {t(text)}" for command, text in lines)])


def serve(settings: Settings, platform: Platform, provider: NewProvider, stop: threading.Event) -> None:
    """Runs until ``stop`` is set. A review that runs then goes on after the next start."""
    path = settings.data / "clawdigger.sqlite3"

    def work() -> None:
        store = Store(path)
        if count := store.continue_interrupted():
            log.info("%d interrupted reviews go on", count)
        service = Service(settings, platform, store, provider)
        while not stop.is_set():
            try:
                worked = service.work()
            except Exception:
                log.exception("the queue is not readable")
                worked = False
            if not worked:
                stop.wait(5)

    store = Store(path)
    threading.Thread(target=work, name="work", daemon=True).start()
    service = Service(settings, platform, store, provider)
    repositories = Repositories(settings, Control(settings.control))
    active = repositories.active()
    log.info("started with %d repositories, writes comments in: %s", len(active),
             ", ".join(filter(repositories.publishes, active)) or "none")
    while not stop.is_set():
        try:
            service.poll()
        except Exception:
            log.exception("polling failed")
        until = time.monotonic() + settings.poll_seconds
        while not stop.wait(min(ORDER_POLL, max(0.0, until - time.monotonic()))) and time.monotonic() < until:
            try:
                service.update_repositories()
            except Exception:
                log.exception("the list of repositories is not up to date")
            try:
                service.orders()
            except Exception:
                log.exception("the orders from the web page are not readable")
            try:
                service.starts()
            except Exception:
                log.exception("the starts from the web page are not readable")
            try:
                service.actions()
            except Exception:
                log.exception("the actions of programs are not readable")
            try:
                service.wake()
            except Exception:
                log.exception("the look after a webhook failed")
