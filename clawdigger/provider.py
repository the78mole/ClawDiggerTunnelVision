"""Access to language models. The rest of the service only knows ``Provider``."""

from __future__ import annotations

import json
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any, Protocol

import anthropic

#: Dollars per million tokens: input, output, cache read. A cache write costs
#: 1.25 times the input. Source: https://platform.claude.com/docs/en/about-claude/pricing
PRICES = {
    "claude-sonnet-5-6": (2.0, 10.0, 0.10),
    "claude-sonnet-5-5": (2.0, 10.0, 0.10),
    "claude-opus-5-6": (4.0, 20.0, 0.20),
    "claude-opus-5-5": (4.0, 20.0, 0.20),
    "claude-fable-5-2": (8.0, 40.0, 0.20),
}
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

    def add(self, other: Usage) -> None:
        self.input += other.input
        self.output += other.output
        self.cache_write += other.cache_write
        self.cache_read += other.cache_read
        self.calls += other.calls

    def cost(self, model: str) -> float:
        price_in, price_out, price_read = PRICES[model]
        return (
            self.input * price_in + self.cache_write * price_in * 1.25
            + self.cache_read * price_read + self.output * price_out
        ) / 1_000_000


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

    def ask(
        self, system: str, material: str, task: str, tools: list[Tool], schema: dict[str, Any]
    ) -> Answer:
        """Lets the model work with the tools until it answers by the schema.

        Calls with the same ``system``, ``material``, tools and schema can share a cache.
        """


class AnthropicProvider:
    """The Messages API, of Anthropic or of a server that offers it as well."""

    def __init__(
        self, model: str, effort: str = "medium", max_cost: float | None = None, client: Any = None,
        on_usage: Callable[[Usage], None] | None = None,
    ) -> None:
        """No call starts once ``max_cost`` dollars are spent. The last call may exceed it.

        ``on_usage`` hears of the tokens after every call, also if the review fails later.
        """
        if model not in PRICES:
            raise ValueError(f"no price known for {model}, known: {', '.join(PRICES)}")
        self.model = model
        self.effort = effort
        self.max_cost = max_cost
        self._spent = 0.0
        self._on_usage = on_usage
        self._client = client or anthropic.Anthropic(max_retries=5)

    def ask(
        self, system: str, material: str, task: str, tools: list[Tool], schema: dict[str, Any]
    ) -> Answer:
        usage = Usage()
        by_name = {tool.name: tool for tool in tools}
        messages: list[dict[str, Any]] = [{"role": "user", "content": [
            {"type": "text", "text": material, "cache_control": {"type": "ephemeral"}},
            {"type": "text", "text": task},
        ]}]
        enforcement_failed = False
        for turn in range(MAX_TURNS + 1):
            if self.max_cost is not None and self._spent >= self.max_cost:
                raise ProviderError(f"cost limit of {self.max_cost:.2f} $ reached", usage)
            try:
                message = self._send(system, messages, tools, schema, last=turn == MAX_TURNS)
            except anthropic.AnthropicError as error:
                raise ProviderError(f"{type(error).__name__}: {error}", usage) from error
            used = _usage(message.usage)
            usage.add(used)
            self._spent += used.cost(self.model)
            if self._on_usage:
                self._on_usage(used)
            if message.stop_reason == "tool_use":
                messages.append({"role": "assistant", "content": message.content})
                messages.append({"role": "user", "content": [
                    _result(block, by_name) for block in message.content if block.type == "tool_use"
                ]})
                continue
            if message.stop_reason == "schema_enforcement_failed" and not enforcement_failed:
                enforcement_failed = True
                continue
            if message.stop_reason != "end_turn":
                raise ProviderError(f"stopped with {message.stop_reason}", usage)
            texts = [block.text for block in message.content if block.type == "text"]
            try:
                return Answer(json.loads(texts[-1]), usage)
            except (IndexError, ValueError) as error:
                raise ProviderError(f"no readable answer: {error}", usage) from error
        raise ProviderError("no answer after the last turn", usage)

    def _send(self, system: str, messages: list, tools: list[Tool], schema: dict, last: bool) -> Any:
        with self._client.messages.stream(
            model=self.model,
            max_tokens=MAX_TOKENS,
            system=[{"type": "text", "text": system, "cache_control": {"type": "ephemeral"}}],
            messages=messages,
            tools=[{"name": tool.name, "description": tool.description, "input_schema": tool.schema,
                    "strict": True} for tool in tools],
            tool_choice={"type": "none" if last else "auto"},
            cache_control={"type": "ephemeral"},
            output_config={"effort": self.effort, "format": {"type": "json_schema", "schema": schema}},
        ) as stream:
            return stream.get_final_message()


def _usage(raw: Any) -> Usage:
    return Usage(raw.input_tokens, raw.output_tokens, raw.cache_creation_input_tokens or 0,
                 raw.cache_read_input_tokens or 0, 1)


def _result(block: Any, tools: dict[str, Tool]) -> dict[str, Any]:
    failed = False
    try:
        text = tools[block.name].call(block.input)
    except Exception as error:  # noqa: BLE001 - the model learns about every failure
        text, failed = f"{type(error).__name__}: {error}", True
    return {"type": "tool_result", "tool_use_id": block.id, "content": text, "is_error": failed}
