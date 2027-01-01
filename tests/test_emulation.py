"""Tests for the check of workflows that emulate arm64.

@relation(REV-070, scope=file)
"""

from __future__ import annotations

from pathlib import Path

import pytest
from test_analysers import messages
from test_review import repo  # noqa: F401

from clawdigger import emulation

QEMU = "      - uses: docker/setup-qemu-action@v4\n"
IMAGE = "      - uses: docker/build-push-action@v7\n        with:\n          platforms: {}\n"


def lines(job: str) -> list[int]:
    return [line for line, _ in emulation.check(f"on: push\njobs:\n  a:\n{job}".encode())]


def job(runner: str, steps: str, more: str = "") -> str:
    return f"    runs-on: {runner}\n{more}    steps:\n{steps}"


@pytest.mark.parametrize("runner", ["ubuntu-latest", "ubuntu-24.04", "[ubuntu-22.04]"])
def test_image_through_qemu(runner: str) -> None:
    assert lines(job(runner, QEMU + IMAGE.format("linux/amd64,linux/arm64"))) == [9]


@pytest.mark.parametrize("runner", [
    "ubuntu-24.04-arm", "macos-latest", "windows-latest", "[self-hosted, linux]", "my-own-runner", "{group: big}",
    "${{ github.event_name == 'push' && 'ubuntu-24.04-arm' || 'ubuntu-latest' }}", "${{ matrix.missing }}"])
def test_native_and_unknown_runners(runner: str) -> None:
    assert lines(job(runner, QEMU + IMAGE.format("linux/arm64"))) == []


def test_only_emulation_counts() -> None:
    assert lines(job("ubuntu-latest", IMAGE.format("linux/amd64,linux/arm64"))) == []  # the Dockerfile compiles for arm64
    assert lines(job("ubuntu-latest", QEMU + IMAGE.format("linux/amd64,linux/riscv64"))) == []
    only_riscv = QEMU + "        with: {platforms: riscv64}\n"
    assert lines(job("ubuntu-latest", only_riscv + IMAGE.format("linux/arm64"))) == []
    assert lines(job("ubuntu-latest", QEMU + "      - if: false\n        run: docker run --platform linux/arm64 x\n")) == []
    script = "      - run: |\n          cargo build --target aarch64-unknown-linux-musl\n          cross build --target aarch64-unknown-linux-gnu\n"
    assert lines(job("ubuntu-latest", script)) == []


def test_scripts() -> None:
    script = ("      - run: |\n"
              "          docker run --privileged tonistiigi/binfmt --install arm64\n"
              "          # docker run --platform linux/arm64 a\n"
              "\n"
              "          docker buildx build \\\n"
              "            --platform linux/amd64,linux/arm64 .\n"
              "          cross test \\\n"
              "            --target aarch64-unknown-linux-gnu\n")
    assert lines(job("ubuntu-latest", script)) == [11, 12]


def test_variables_of_the_workflow() -> None:
    """This is how the image of ClawDigger was built until version 0.19.1."""
    matrix = "    strategy:\n      matrix:\n        platform: [amd64, arm64]\n    env:\n      BINFMT: tonistiigi/binfmt@sha256:1\n"
    steps = ("      - if: matrix.platform != 'amd64'\n        run: docker run --privileged \"${BINFMT}\" --install \"$PLATFORM\"\n"
             "      - run: |\n          docker buildx build --platform \"linux/${PLATFORM}\" .\n"
             "        env:\n          PLATFORM: ${{ matrix.platform }}\n")
    assert lines(job("ubuntu-latest", steps, matrix)) == [14]
    assert lines(job("ubuntu-latest", steps.replace("run: |\n", "run: >\n          docker buildx build\n").replace(
        "docker buildx build --platform", "--platform"), matrix)) == [15]
    assert lines(job("ubuntu-24.04-arm", steps, matrix)) == []


def test_variable_as_input_of_an_action() -> None:
    env = "    env: {PLATFORMS: 'linux/amd64,linux/arm64'}\n"
    assert lines(job("ubuntu-latest", QEMU + IMAGE.format("${{ env.PLATFORMS }}"), env)) == [10]


@pytest.mark.parametrize("sign", ["&&", "||", ";", "|"])
def test_target_of_the_next_command(sign: str) -> None:
    run = f"      - run: cross test --target x86_64-unknown-linux-gnu {sign} cross build --target aarch64-unknown-linux-gnu\n"
    assert lines(job("ubuntu-latest", run)) == []


def test_other_actions() -> None:
    arch = "      - uses: uraimo/run-on-arch-action@v3\n        with:\n          arch: {}\n"
    assert lines(job("ubuntu-latest", arch.format("aarch64"))) == [8]
    assert lines(job("ubuntu-latest", arch.format("riscv64"))) == []
    wheels = "      - uses: pypa/cibuildwheel@v4\n"
    assert lines(job("ubuntu-latest", wheels)) == []
    assert lines(job("ubuntu-latest", wheels, "    env:\n      CIBW_ARCHS_LINUX: x86_64 aarch64\n")) == [6]
    assert lines(job("ubuntu-latest", wheels + "        env: {CIBW_ARCHS: native}\n",
                     "    env:\n      CIBW_ARCHS: all\n")) == []
    own = "    strategy:\n      matrix:\n        os: [ubuntu-24.04-arm, windows-latest]\n    env:\n      CIBW_ARCHS_LINUX: aarch64\n"
    assert lines(job("${{ matrix.os }}", wheels, own)) == []


@pytest.mark.parametrize("more", [
    "    env:\n      ? [a]\n      : b\n", "    strategy: {matrix: {? [a] : [1], ? {b: c} : [2]}}\n",
    "    strategy: {matrix: {include: [{? [a] : 1}, {d: {? [e] : 1}}]}}\n"])
def test_list_as_a_name(more: str) -> None:
    """Found by the fuzzing. The rest of the file still counts."""
    assert lines(job("ubuntu-latest", "      - run: cross test --target aarch64-unknown-linux-gnu\n", more)) == [7 + more.count("\n") - 1]


def test_matrix() -> None:
    steps = QEMU + IMAGE.format("${{ matrix.platform }}")
    own = "    strategy:\n      matrix:\n        include:\n          - {{platform: linux/amd64, os: ubuntu-latest}}\n" \
          "          - {{platform: linux/arm64, os: {}}}\n"
    assert lines(job("${{ matrix.os }}", steps, own.format("ubuntu-24.04-arm"))) == []
    assert lines(job("${{ matrix.os }}", steps, own.format("ubuntu-latest"))) == [14]
    product = "    strategy:\n      matrix:\n        os: [ubuntu-latest, ubuntu-24.04-arm]\n" \
              "        platform: [linux/amd64, linux/arm64]\n"
    exclude = "        exclude:\n          - {os: ubuntu-latest, platform: linux/arm64}\n"
    assert lines(job("${{ matrix.os }}", steps, product)) == [13]
    assert lines(job("${{ matrix.os }}", steps, product + exclude)) == []
    added = "    strategy:\n      matrix:\n        platform: [linux/amd64, linux/arm64]\n        include:\n" \
            "          - {{platform: linux/arm64, os: {}}}\n          - {{platform: linux/amd64, os: ubuntu-latest}}\n"
    assert lines(job("${{ matrix.os }}", steps, added.format("ubuntu-24.04-arm"))) == []
    assert lines(job("${{ matrix.os }}", steps, added.format("ubuntu-latest"))) == [15]
    nested = "    strategy:\n      matrix:\n        t: [{os: ubuntu-latest, p: linux/arm64}]\n"
    assert lines(job("${{ matrix.t.os }}", QEMU + IMAGE.format("${{ matrix.t.p }}"), nested)) == [12]


@pytest.mark.parametrize(("condition", "runs"), [
    ("matrix.target == 'aarch64'", False), ("${{ matrix.target != 'AARCH64' }}", True), ("runner.arch == 'ARM64'", False),
    ("github.ref == 'refs/heads/main' && matrix.target == 'x86_64'", True), ("runner.os == 'Linux'", True),
    ("contains(matrix.target, 'aarch64')", False), ("matrix.target == 'x' || matrix.other", False), ("always()", True)])
def test_conditions_of_steps(condition: str, runs: bool) -> None:
    matrix = ("    strategy:\n      matrix:\n        include:\n          - {target: x86_64, os: ubuntu-latest}\n"
              "          - {target: aarch64, os: ubuntu-24.04-arm}\n")
    step = f"      - if: {condition}\n        run: cross test --target aarch64-unknown-linux-gnu\n"
    assert lines(job("${{ matrix.os }}", step, matrix)) == ([12] if runs else [])


def test_native_build_that_only_does_more() -> None:
    """The core of DenLab: the job for aarch64 takes longer because it also runs the tests."""
    matrix = ("    strategy:\n      matrix:\n        include:\n"
              "          - {platform: linux-x86_64, os: ubuntu-latest, targets: x86_64-unknown-linux-musl}\n"
              "          - {platform: linux-aarch64, os: ubuntu-24.04-arm, targets: aarch64-unknown-linux-musl}\n")
    steps = ("      - if: matrix.platform != 'linux-x86_64'\n        run: cargo test --workspace --locked\n"
             "      - run: cargo build --release --locked --target ${{ matrix.targets }}\n")
    assert lines(job("${{ matrix.os }}", steps, matrix)) == []


@pytest.mark.parametrize("text", ["", "a: [", "- a", "jobs: 1", "jobs: {a: 1, b: {steps: [1], runs-on: ubuntu-latest}}",
                                  "jobs: {a: {runs-on: ubuntu-latest, strategy: {matrix: '${{ x }}'}, steps: x}}", "[" * 100_000,
                                  "jobs: {a: {runs-on: ubuntu-latest, strategy: {matrix: {include: [&a {b: *a}]}}}}"])
def test_strange_files(text: str) -> None:
    assert emulation.check(text.encode()) == []


def test_huge_matrix_ends_soon() -> None:
    lists = "".join(f"        k{n}: [{', '.join(map(str, range(50)))}]\n" for n in range(20))
    assert lines(job("ubuntu-latest", QEMU + IMAGE.format("linux/arm64"), "    strategy:\n      matrix:\n" + lists))


def test_message_on_a_changed_line(repo: Path) -> None:  # noqa: F811
    """@relation(REV-003, scope=function)"""
    path = ".github/workflows/a.yml"
    text = "on: push\njobs:\n  a:\n" + job("ubuntu-latest", QEMU + IMAGE.format("linux/amd64,linux/arm64"))
    assert messages(repo, "emulation", {path: text}) == [(path, 9, "emulated-arm64")]
