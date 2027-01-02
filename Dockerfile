# @relation(DEL-004, scope=file)
# One image for the containers engine-1 to engine-4 and checkers of compose.yml: the review engine and the static analysers.

FROM node:26-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS node
WORKDIR /opt/analysers
COPY deploy/analysers/package.json deploy/analysers/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund

# Only for the build: installs the analysers in Python, is not in the image.
FROM ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f AS uv

# The first process of these containers, and the programs that it starts for every job.
FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS go
WORKDIR /source
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
ARG CLAWDIGGER_VERSION=0.0.0
RUN CGO_ENABLED=0 go build -trimpath -o /programs/ \
        -ldflags="-s -w -X github.com/the78mole/ClawDiggerTunnelVision/internal/version.Number=${CLAWDIGGER_VERSION}" \
        ./cmd/clawdigger-sandbox ./cmd/clawdigger-checkers ./cmd/clawdigger-engine

# Some of the analysers are written in Python. Nothing of ClawDigger is.
FROM python:3.15-slim-trixie@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a
# The container is read-only and cannot compile the packages later, so uv does it here.
ENV UV_NO_CACHE=1 UV_COMPILE_BYTECODE=1 UV_PYTHON_DOWNLOADS=never
# Node.js 26 needs libatomic1 on amd64, and the slim image of Python does not have it.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ghdl git libatomic1 zsh \
    && rm -rf /var/lib/apt/lists/*
COPY deploy/analysers/requirements.txt /opt/analysers/
RUN --mount=from=uv,source=/uv,target=/bin/uv \
    uv venv /opt/analysers/python \
    && uv pip install --python /opt/analysers/python --require-hashes -r /opt/analysers/requirements.txt \
    && useradd --uid 10001 --create-home clawdigger \
    && install -d -o clawdigger -g clawdigger /lists /run/clawdigger
COPY --from=node /usr/local/bin/node /opt/analysers/bin/
COPY --from=node /opt/analysers/node_modules /opt/analysers/node_modules
COPY --from=go /programs/ /usr/local/bin/
# Programs of ClawDigger come first, then those of the analysers.
ENV PATH=/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin:/opt/analysers/python/bin:/opt/analysers/node_modules/.bin:/opt/analysers/bin \
    PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
USER 10001
ENTRYPOINT ["clawdigger-engine"]
