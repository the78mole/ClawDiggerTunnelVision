# @relation(DEL-004, scope=file)
# One image for both containers of compose.yml: the service and the checkers.

FROM node:24-trixie-slim@sha256:fc3d17e5f2086c620cceb5410af6a7b1e44e6e3079865fbd991101784c896fe6 AS node
WORKDIR /opt/analysers
COPY deploy/analysers/package.json deploy/analysers/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund

FROM python:3.14-slim-trixie@sha256:6d1ef73b35eb9aa9e2e268517bc82e2e8ec7a74dbac397b46c70b020331084d0 AS base
ENV PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1 PIP_ROOT_USER_ACTION=ignore

FROM base AS package
WORKDIR /source
COPY pyproject.toml README.md LICENSE ./
COPY tools/package_version.py tools/
COPY clawdigger clawdigger
ARG CLAWDIGGER_VERSION=0.0.0
RUN CLAWDIGGER_VERSION="${CLAWDIGGER_VERSION}" pip wheel . --no-deps --wheel-dir /dist

FROM base
RUN apt-get update \
    && apt-get install -y --no-install-recommends git tzdata zsh \
    && rm -rf /var/lib/apt/lists/*
# The analysers have their own environment, so that they do not mix with the service.
COPY deploy/analysers/requirements.txt /opt/analysers/
RUN python -m venv /opt/analysers/python \
    && /opt/analysers/python/bin/pip install -r /opt/analysers/requirements.txt
COPY --from=node /usr/local/bin/node /opt/analysers/bin/
COPY --from=node /opt/analysers/node_modules /opt/analysers/node_modules
COPY --from=package /dist /tmp/dist
RUN pip install /tmp/dist/*.whl && rm -r /tmp/dist \
    && useradd --uid 10001 --create-home clawdigger \
    && install -d -o clawdigger -g clawdigger /data /run/clawdigger
# Programs of the service come first, then those of the analysers.
ENV PATH=/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin:/opt/analysers/python/bin:/opt/analysers/node_modules/.bin:/opt/analysers/bin \
    PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
USER 10001
ENTRYPOINT ["clawdigger"]
CMD ["serve"]
