"""Access to language models. The rest of the service only knows ``Provider``."""

from __future__ import annotations

import json
from collections.abc import Callable
from dataclasses import asdict, dataclass, field
from typing import Any, ClassVar, Protocol

import anthropic

#: Dollars per million tokens: input, output, cache read. A cache write costs
#: 1.25 times the input, or 2 times if it is kept for an hour. Batches cost half. Source: https://platform.claude.com/docs/en/about-claude/pricing
PRICES = {
    "claude-sonnet-5-6": (2.0, 10.0, 0.10),
    "claude-sonnet-5-5": (2.0, 10.0, 0.10),
    "claude-opus-5-6": (4.0, 20.0, 0.20),
    "claude-opus-5-5": (4.0, 20.0, 0.20),
    "claude-fable-5-2": (8.0, 40.0, 0.20),
}
#: What a batch costs of these prices.
BATCH_SHARE = 0.5
#: Models that only write the reviewer's guide, for short prompts and for prompts of more than LONG_PROMPT tokens.
SMALL_PRICES = {"claude-haiku-5-5": ((0.10, 0.50, 0.01), (0.50, 2.50, 0.05))}
LONG_PROMPT = 100_000
EFFORTS = ("low", "medium", "high", "xhigh", "max")
MAX_TURNS = 40
MAX_TOKENS = 32_000


class ProviderError(Exception):
    """The model gave no usable answer. ``usage`` holds what it cost anyway."""

    def __init__(self, text: str, usage: Usage) -> None:
        super().__init__(text)
        self.usage = usage


@dataclass
class Usage:
    input: int = 0
    output: int = 0
    cache_write: int = 0
    cache_read: int = 0
    calls: int = 0
    cache_write_hour: int = 0  # part of cache_write that is kept for an hour
    saved: float = 0.0  # dollars that batches saved

    def add(self, other: Usage) -> None:
        self.input += other.input
        self.output += other.output
        self.cache_write += other.cache_write
        self.cache_read += other.cache_read
        self.calls += other.calls
        self.cache_write_hour += other.cache_write_hour
        self.saved += other.saved

    def cost(self, model: str) -> float:
        if model in SMALL_PRICES:
            prompt = self.input + self.cache_write + self.cache_read
            price_in, price_out, price_read = SMALL_PRICES[model][prompt > LONG_PROMPT * max(1, self.calls)]
        else:
            price_in, price_out, price_read = PRICES[model]
        return (
            self.input * price_in + (self.cache_write * 1.25 + self.cache_write_hour * 0.75) * price_in
            + self.cache_read * price_read + self.output * price_out
        ) / 1_000_000 - self.saved


@dataclass(frozen=True)
class Tool:
    name: str
    description: str
    schema: dict[str, Any]
    call: Callable[[dict[str, Any]], str]


@dataclass(frozen=True)
class Answer:
    data: dict[str, Any]
    usage: Usage


class Provider(Protocol):
    model: str
    #: Called before every request to the model. What it raises ends ``ask``.
    before_request: Callable[[], None]

    def ask(
        self, system: str, material: str, task: str, tools: list[Tool], schema: dict[str, Any]
    ) -> Answer:
        """Lets the model work with the tools until it answers by the schema.

        Calls with the same ``system``, ``material``, tools and schema can share a cache.
        """


@dataclass
class Conversation:
    """One call of ``ask`` between two answers of the model. All of it can be written as JSON."""

    request: dict[str, Any]
    turns: int = 0
    enforcement_failed: bool = False
    usage: Usage = field(default_factory=Usage)
    batch: str = ""  # ID of the batch that holds the request now


class AnthropicProvider:
    """The Messages API, of Anthropic or of a server that offers it as well."""

    _cache: ClassVar[dict[str, str]] = {"type": "ephemeral"}

    def __init__(
        self, model: str, effort: str = "medium", max_cost: float | None = None, client: Any = None,
        on_usage: Callable[[Usage], None] | None = None,
    ) -> None:
        """No call starts once ``max_cost`` dollars are spent. The last call may exceed it.

        ``on_usage`` hears of the tokens after every call, also if the review fails later.
        """
        if model not in PRICES and model not in SMALL_PRICES:
            raise ValueError(f"no price known for {model}, known: {', '.join(PRICES)}")
        self.model = model
        self.effort = effort
        self.max_cost = max_cost
        self._spent = 0.0
        self._on_usage = on_usage
        self.before_request: Callable[[], None] = lambda: None
        self._client = client or anthropic.Anthropic(max_retries=5)

    def ask(
        self, system: str, material: str, task: str, tools: list[Tool], schema: dict[str, Any]
    ) -> Answer:
        by_name = {tool.name: tool for tool in tools}
        talk = self._load() or Conversation(self._request(system, material, task, tools, schema))
        usage = talk.usage
        while talk.turns <= MAX_TURNS:
            if self.max_cost is not None and self._spent >= self.max_cost:
                raise ProviderError(f"cost limit of {self.max_cost:.2f} $ reached", usage)
            if tools:  # without tools, the API refuses a choice
                talk.request["tool_choice"] = {"type": "none" if talk.turns == MAX_TURNS else "auto"}
            self.before_request()
            try:
                message, batched = self._send(talk)
            except anthropic.AnthropicError as error:
                raise ProviderError(f"{type(error).__name__}: {error}", usage) from error
            used = self._count(message, batched)
            usage.add(used)
            self._spent += used.cost(self.model)
            if self._on_usage:
                self._on_usage(used)
            talk.turns += 1
            if message.stop_reason == "tool_use":
                talk.request["messages"] += [
                    {"role": "assistant", "content": message.content},
                    {"role": "user", "content": [
                        _result(block, by_name) for block in message.content if block.type == "tool_use"]},
                ]
            elif message.stop_reason == "schema_enforcement_failed" and not talk.enforcement_failed:
                talk.enforcement_failed = True
            elif message.stop_reason != "end_turn":
                self._save(None)
                raise ProviderError(f"stopped with {message.stop_reason}", usage)
            else:
                texts = [block.text for block in message.content if block.type == "text"]
                try:
                    return Answer(json.loads(texts[-1]), usage)
                except (IndexError, ValueError) as error:
                    self._save(None)
                    raise ProviderError(f"no readable answer: {error}", usage) from error
            self._save(talk)
        self._save(None)
        raise ProviderError("no answer after the last turn", usage)

    def _count(self, message: Any, batched: bool) -> Usage:
        used = _usage(message.usage)
        if batched:
            used.saved = used.cost(self.model) * (1 - BATCH_SHARE)
        return used

    def _load(self) -> Conversation | None:
        """A conversation that was interrupted. Only batches need this."""
        return None

    def _save(self, talk: Conversation | None) -> None:
        """Keeps the conversation, or forgets it."""

    def _request(self, system: str, material: str, task: str, tools: list[Tool], schema: dict) -> dict[str, Any]:
        return {
            "model": self.model,
            "max_tokens": MAX_TOKENS,
            "system": [{"type": "text", "text": system, "cache_control": self._cache}],
            "messages": [{"role": "user", "content": [
                {"type": "text", "text": material, "cache_control": self._cache},
                {"type": "text", "text": task},
            ]}],
            "tools": [{"name": tool.name, "description": tool.description, "input_schema": tool.schema,
                       "strict": True} for tool in tools],
            "cache_control": self._cache,
            "output_config": {"effort": self.effort, "format": {"type": "json_schema", "schema": schema}},
        }

    def _send(self, talk: Conversation) -> tuple[Any, bool]:
        """Gives the message and whether it has the price of a batch."""
        with self._client.messages.stream(**talk.request) as stream:
            return stream.get_final_message(), False


class BatchWaiting(Exception):  # no error: the answer comes later
    """The request lies in a batch that is not finished. The same ``ask`` later goes on from here."""


class Memory(Protocol):
    """Where a conversation waits for the answer of a batch."""

    def load(self) -> str | None: ...

    def save(self, text: str | None) -> None: ...

    def cancelled(self, batch: str) -> None:
        """Notes a batch whose cost is not known yet, see ``BatchProvider.settle``."""


class BatchProvider(AnthropicProvider):
    """Sends every request as a batch of its own, for half the price and with an unknown delay.

    With ``hurry`` all requests go out at once. A batch that is not finished is taken back,
    and its request goes out again without waiting for that.

    @relation(REV-037, REV-038, scope=class)
    """

    # Most batches need longer than the 5 minutes that the cache lasts otherwise.
    _cache: ClassVar[dict[str, str]] = {"type": "ephemeral", "ttl": "1h"}

    def __init__(self, model: str, effort: str, memory: Memory, hurry: bool, client: Any = None,
                 on_usage: Callable[[Usage], None] | None = None) -> None:
        super().__init__(model, effort, client=client, on_usage=on_usage)
        self._memory = memory
        self._hurry = hurry

    def check(self) -> None:
        """Raises ``BatchWaiting`` while a batch is not finished."""
        talk = self._load()
        if talk is None or not talk.batch:
            return
        try:
            state = self._client.messages.batches.retrieve(talk.batch).processing_status
            if state != "ended" and self._hurry:
                self._memory.cancelled(talk.batch)
                talk.batch = ""
                self._save(talk)
                return
        except anthropic.NotFoundError as error:
            talk.batch = ""
            self._save(talk)
            raise ProviderError("the batch no longer exists", Usage()) from error
        except anthropic.AnthropicError as error:
            raise ProviderError(f"{type(error).__name__}: {error}", Usage()) from error
        if state != "ended":
            raise BatchWaiting

    def settle(self, batch: str) -> bool:
        """Cancels a batch and counts its tokens if the model answered all the same. ``False``: not finished yet."""
        batches = self._client.messages.batches
        try:
            state = batches.retrieve(batch).processing_status
            if state == "in_progress":
                state = batches.cancel(batch).processing_status
            if state != "ended":
                return False
            result = next(iter(batches.results(batch))).result
        except anthropic.NotFoundError:
            return True
        except anthropic.AnthropicError as error:
            raise ProviderError(f"{type(error).__name__}: {error}", Usage()) from error
        if result.type == "succeeded" and self._on_usage:
            self._on_usage(self._count(result.message, batched=True))
        return True

    def _load(self) -> Conversation | None:
        text = self._memory.load()
        if text is None:
            return None
        found = json.loads(text)
        return Conversation(**found | {"usage": Usage(**found["usage"])})

    def _save(self, talk: Conversation | None) -> None:
        self._memory.save(talk and json.dumps(asdict(talk), default=_plain))

    def _send(self, talk: Conversation) -> tuple[Any, bool]:
        if not talk.batch:
            if self._hurry:
                return super()._send(talk)
            request: Any = {"custom_id": "review", "params": talk.request}
            talk.batch = self._client.messages.batches.create(requests=[request]).id
            self._save(talk)
            raise BatchWaiting
        self.check()
        if not talk.batch:
            return super()._send(talk)
        result = next(iter(self._client.messages.batches.results(talk.batch))).result
        talk.batch = ""
        if result.type == "succeeded":
            return result.message, True
        self._save(talk)
        if result.type == "errored":
            raise ProviderError(f"the batch failed: {result.error.error.message}", talk.usage)
        # Taken back, or not begun within the 24 hours that a batch has.
        return super()._send(talk)


def _plain(block: Any) -> Any:
    """A block of the model as it came, because the API refuses changed ones."""
    return block.to_dict()


def _usage(raw: Any) -> Usage:
    written = raw.cache_creation_input_tokens or 0
    details = getattr(raw, "cache_creation", None)
    hour = (details.ephemeral_1h_input_tokens or 0) if details else 0
    return Usage(raw.input_tokens, raw.output_tokens, written, raw.cache_read_input_tokens or 0, 1,
                 cache_write_hour=hour)


def _result(block: Any, tools: dict[str, Tool]) -> dict[str, Any]:
    failed = False
    try:
        text = tools[block.name].call(block.input)
    except Exception as error:  # noqa: BLE001 - the model learns about every failure
        text, failed = f"{type(error).__name__}: {error}", True
    return {"type": "tool_result", "tool_use_id": block.id, "content": text, "is_error": failed}
