# syntax=docker/dockerfile:1.7
FROM node:22-bookworm-slim

ARG TARGETARCH
ARG GO_VERSION=1.25.5
ARG CLAUDE_CODE_VERSION=2.1.346
ARG CODEX_VERSION=0.177.4
ARG OPENCODE_VERSION=1.19.6
ARG PI_VERSION=1.10.0
ARG PI_WEB_ACCESS_VERSION=0.48.0

ENV DEBIAN_FRONTEND=noninteractive \
    LANG=C.UTF-8 \
    IS_SANDBOX=1 \
    DISABLE_AUTOUPDATER=1 \
    NPM_CONFIG_UPDATE_NOTIFIER=false

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates curl wget git jq ripgrep unzip xz-utils bzip2 file less procps \
      openssh-client build-essential \
      python3 python3-pip python3-venv python-is-python3 \
 && rm -rf /var/lib/apt/lists/*

RUN case "${TARGETARCH:-$(dpkg --print-architecture)}" in \
      amd64) goarch=amd64 ;; \
      arm64) goarch=arm64 ;; \
      *) echo "unsupported arch ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
 && curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${goarch}.tar.gz" | tar -C /usr/local -xz

RUN npm install -g \
      "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
      "@openai/codex@${CODEX_VERSION}" \
      "opencode-ai@${OPENCODE_VERSION}" \
      "@earendil-works/pi-coding-agent@${PI_VERSION}" \
 && npm cache clean --force

COPY install-bin.sh /usr/local/bin/lightsage-install-bin
RUN chmod 755 /usr/local/bin/lightsage-install-bin \
 && mkdir -p /workspace /opt/lightsage/bin \
 && chown -R node:node /workspace /opt/lightsage

USER node
# Install scripts such as Stripe's read $SHELL under `set -u` to pick a profile.
ENV HOME=/home/node \
    SHELL=/bin/bash \
    GOPATH=/home/node/go \
    PIP_BREAK_SYSTEM_PACKAGES=1 \
    NPM_CONFIG_PREFIX=/home/node/.npm-global
ENV PATH=/opt/lightsage/bin:/home/node/.local/bin:/home/node/.npm-global/bin:/home/node/go/bin:/usr/local/go/bin:${PATH}

RUN mkdir -p /home/node/.local/bin /home/node/.npm-global /home/node/.claude/skills \
      /home/node/.codex /home/node/.config/opencode /home/node/.local/share/opencode \
      /home/node/.pi/agent/skills /home/node/.lightsage \
 && pi install "npm:pi-web-access@${PI_WEB_ACCESS_VERSION}" \
 && claude --version && codex --version && opencode --version && pi --version \
 && node --version && python3 --version && go version

WORKDIR /workspace
CMD ["sleep", "infinity"]
