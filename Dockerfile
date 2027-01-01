# @relation(DEL-004, scope=file)
# One image for both containers of compose.yml: the service and the checkers.

FROM node:26-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS node
WORKDIR /opt/analysers
COPY deploy/analysers/package.json deploy/analysers/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
WORKDIR /opt/swagger-ui
COPY deploy/swagger-ui/package.json deploy/swagger-ui/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund

# Only for the build: installs the Python packages, is not in the image.
FROM ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f AS uv

FROM python:3.15-slim-trixie@sha256:0f67aa500f18586fe4e9bb124c4431661e28e5254fddab76027fc8b8fc751b8a AS base
# The container is read-only and cannot compile the packages later, so uv does it here.
ENV UV_NO_CACHE=1 UV_COMPILE_BYTECODE=1 UV_PYTHON_DOWNLOADS=never

FROM base AS package
WORKDIR /source
COPY pyproject.toml README.md LICENSE requirements-dev.txt ./
COPY tools/package_version.py tools/
COPY clawdigger clawdigger
ARG CLAWDIGGER_VERSION=0.0.0
RUN --mount=from=uv,source=/uv,target=/bin/uv \
    CLAWDIGGER_VERSION="${CLAWDIGGER_VERSION}" uv build --wheel --out-dir /dist \
    --build-constraints requirements-dev.txt --require-hashes

FROM base
# Node.js 26 needs libatomic1 on amd64, and the slim image of Python does not have it.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ghdl git libatomic1 tzdata zsh \
    && rm -rf /var/lib/apt/lists/*
# The analysers have their own environment, so that they do not mix with the service.
COPY deploy/analysers/requirements.txt /opt/analysers/
RUN --mount=from=uv,source=/uv,target=/bin/uv \
    uv venv /opt/analysers/python \
    && uv pip install --python /opt/analysers/python --require-hashes -r /opt/analysers/requirements.txt
COPY --from=node /usr/local/bin/node /opt/analysers/bin/
COPY --from=node /opt/analysers/node_modules /opt/analysers/node_modules
# The page for trying out the API.
WORKDIR /opt/swagger-ui
COPY --from=node /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui.css \
    /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui-bundle.js \
    /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui-bundle.js.LICENSE.txt \
    /opt/swagger-ui/node_modules/swagger-ui-dist/LICENSE \
    /opt/swagger-ui/node_modules/swagger-ui-dist/NOTICE ./
WORKDIR /
COPY --from=package /dist /tmp/dist
COPY requirements.txt /tmp/dist/
RUN --mount=from=uv,source=/uv,target=/bin/uv \
    uv pip install --system --require-hashes -r /tmp/dist/requirements.txt \
    && uv pip install --system --no-deps /tmp/dist/*.whl && uv pip check --system && rm -r /tmp/dist \
    && useradd --uid 10001 --create-home clawdigger \
    && install -d -o clawdigger -g clawdigger /data /control /lists /wake /tokens /actions /run/clawdigger
# Programs of the service come first, then those of the analysers.
ENV PATH=/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin:/opt/analysers/python/bin:/opt/analysers/node_modules/.bin:/opt/analysers/bin \
    PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
USER 10001
ENTRYPOINT ["clawdigger"]
CMD ["serve"]
