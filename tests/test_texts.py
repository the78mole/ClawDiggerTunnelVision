"""The fixed texts in every language.

@relation(REV-047, scope=file)
"""

from __future__ import annotations

import base64
import json
import string
from pathlib import Path
from typing import Any

import pytest
from test_checks import Checks
from test_commands import COMMENT, Talk
from test_publish import GUIDE, key  # noqa: F401
from test_review import FakeProvider, commit, decision, finding
from test_service import NONE, World

from clawdigger import requirements, service, texts
from clawdigger.github import GitHub
from clawdigger.platform import PlatformError
from clawdigger.provider import Answer, ProviderError, Usage
from clawdigger.texts import Texts, translate


class Translator(FakeProvider):
    """Writes "fr:" in front of every text, except for those in ``other``."""

    def __init__(self, **other: str) -> None:
        super().__init__()
        self.other = other

    def ask(self, _system: str, material: str, _task: str, _tools: Any, _schema: Any) -> Answer:
        return Answer({"texts": [{"number": item["number"], "text": self.other.get(item["text"], f"fr:{item['text']}")}
                                 for item in json.loads(material)]}, Usage())


def french(world: World) -> dict[str, Any]:
    """The answer of the model for all fixed texts."""
    known = world.store.texts("French")
    assert not known
    missing = Texts("French").missing
    material = json.dumps([{"number": n, "text": texts._numbered(text)} for n, text in enumerate(missing)])
    return Translator().ask("", material, "", [], {}).data


@pytest.fixture
def world(tmp_path: Path) -> World:
    return World(tmp_path, "publish: [a/b]\n")


def test_every_text_has_a_german_one_with_the_same_gaps() -> None:
    assert set(requirements.TEXTS.values()) <= set(texts._GERMAN)
    for english, german in texts._GERMAN.items():
        gaps = [sorted(gap or "" for _, gap, _, _ in string.Formatter().parse(text) if gap is not None)
                for text in (english, german)]
        assert gaps[0] == gaps[1], english


def test_only_other_languages_need_a_translation() -> None:
    assert Texts("English").missing == Texts("German").missing == []
    assert len(Texts("French").missing) == len(texts._GERMAN)


@pytest.mark.parametrize(("text", "answer", "expected"), [
    ("{} open", "ouverts : {0}", "ouverts : 7"),
    ("{0} names {1}.", "{1} est dans {0}.", "8 est dans 7."),
    ("{} open", "ouverts", "7 open"),
    ("{} open", "{0} {0} ouverts", "7 open"),
    ("{} open", "{0.__class__} ouverts", "7 open"),
    ("new", "", "new"),
    ("new", "<b>nouveau</b>", "new"),
    ("high", 'haut" onload="x', "high"),
    ("new", "nouveau\n# x", "new"),
    ("new", "[nouveau](//x)", "new"),
    ("new", "nouveau | x", "new"),
    ("new", "nouveau " * 20, "new"),
    ("Start with `{}`.", "Avec `{0}`.", "Avec `7`."),
    ("Start with `{}`.", "Avec {0}.", "Start with `7`."),
    ("By [C]({}).", "Par [C]({0}).", "Par [C](7)."),
    ("By [C]({}).", "Par [D]({0}).", "By [C](7)."),
])
def test_translations_that_do_not_fit_stay_english(text: str, answer: str, expected: str) -> None:
    known = translate(Translator(**{texts._numbered(text): answer}), "French", [text])
    assert Texts("French", known)(text, 7, 8) == expected


def test_translated_once_for_checks_and_reviews(world: World) -> None:
    checks = Checks(world)
    commit(world.origin, {".clawdigger.yml": "language: French\n"})
    world.push(1, {"b.py": "a = 1\n"})
    world.service.poll()
    assert checks.states()[0][3] == "The review starts in about 5 min"  # no translation yet
    world.answers = [french(world), {"findings": [finding()]}, NONE, NONE, {"decisions": [decision(1, "keep")]}, GUIDE]
    world.round()
    world.service.poll()
    assert checks.states()[0][3] == "fr:Changes recommended"
    assert "fr:Blocking findings: 1" in checks.guides[0].text
    assert "fr:Open findings: 1" in checks.done[0].text
    world.push(2, {"c.py": "a = 1\n"})
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    assert world.answers == []
    assert world.states()[-1] == (2, "done")


def test_without_an_answer_the_texts_are_english(world: World) -> None:
    checks = Checks(world)
    commit(world.origin, {".clawdigger.yml": "language: French\n"})
    world.push(1, {"b.py": "a = 1\n"})
    down = ProviderError("overloaded", Usage())
    world.answers = [down, NONE, NONE, NONE, down, GUIDE]
    world.round()
    assert world.states() == [(1, "done")]
    assert "No blocking finding" in checks.guides[0].text


def test_answers_and_checks_in_the_language_of_the_repository(world: World) -> None:
    """The setting of the installation does not count."""
    talk = Talk(world)
    commit(world.origin, {".clawdigger.yml": "language: German\n"})
    world.now += service.LANGUAGE_AGE
    world.push(1, {"b.py": "a = 1\n"})
    talk.say(COMMENT)
    world.service.poll()
    world.service.work()
    assert talk.answers[0].startswith("Das Review zu Commit")


def test_a_new_language_leaves_finished_checks_alone(world: World) -> None:
    checks = Checks(world)
    world.push(1, {"b.py": "a = 1\n"})
    world.answers = [NONE, NONE, NONE, GUIDE]
    world.round()
    world.service.poll()
    calls = checks.calls
    commit(world.origin, {".clawdigger.yml": "language: German\n"})
    world.now += service.LANGUAGE_AGE
    world.service.poll()
    assert (checks.calls, checks.states()[0][3]) == (calls, "No open findings")


def test_unreadable_file_keeps_the_language(world: World, monkeypatch: pytest.MonkeyPatch) -> None:
    commit(world.origin, {".clawdigger.yml": "language: German\n"})
    assert world.service._language("a/b") == "German"

    def fail(*_given: Any) -> str:
        raise PlatformError("down", 500)

    monkeypatch.setattr(world.github, "file", fail)
    world.now += service.LANGUAGE_AGE
    assert world.service._language("a/b") == "German"


@pytest.mark.parametrize(("answer", "expected"), [
    ({"type": "file", "content": base64.b64encode(b"language: German\n").decode()}, "language: German\n"),
    ({"type": "symlink"}, None), ([], None), (PlatformError("Not Found", 404), None),
])
def test_file_of_a_repository(key: str, answer: Any, expected: str | None) -> None:  # noqa: F811
    def server(_method: str, address: str, _headers: Any, _body: Any) -> Any:
        if "/contents/" not in address:
            return {"id": 5, "token": "x", "expires_at": "2099-01-01T00:00:00Z"}
        assert address == "https://api.github.com/repos/a/b/contents/.clawdigger.yml"
        if isinstance(answer, PlatformError):
            raise answer
        return answer

    assert GitHub("https://github.com", 7, key, server).file("a/b", ".clawdigger.yml") == expected
