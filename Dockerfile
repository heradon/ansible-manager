# syntax=docker/dockerfile:1

# ---- Frontend build -------------------------------------------------------
FROM node:24-bookworm-slim AS web
WORKDIR /src/web

RUN npm install -g pnpm@11.28.5

COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile

COPY web/ ./
RUN pnpm build

# ---- Go build -------------------------------------------------------------
FROM golang:1.24-bookworm AS build
WORKDIR /src

ARG VERSION=0.1.0
ARG COMMIT=docker
ARG BUILT=unknown

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=web /src/internal/webdist/dist ./internal/webdist/dist

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w \
      -X ansible-manager/internal/version.Version=${VERSION} \
      -X ansible-manager/internal/version.Commit=${COMMIT} \
      -X ansible-manager/internal/version.Built=${BUILT}" \
    -o /out/ansible-manager ./cmd/ansible-manager

# ---- Runtime --------------------------------------------------------------
FROM debian:13-slim

ARG UID=1000
ARG GID=1000

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        bash \
        ca-certificates \
        curl \
        git \
        openssh-client \
        sshpass \
        tar \
        gzip \
        xz-utils \
        unzip \
        procps \
        tzdata \
    && rm -rf /var/lib/apt/lists/*

RUN groupadd --gid "${GID}" ansible-manager \
    && useradd --uid "${UID}" --gid "${GID}" --no-create-home \
        --home-dir /opt/ansible-manager/data/home --shell /usr/sbin/nologin \
        ansible-manager

WORKDIR /opt/ansible-manager

COPY --from=build /out/ansible-manager ./ansible-manager
COPY config.example.yaml ./config.yaml
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

RUN chmod 0755 ./ansible-manager /usr/local/bin/docker-entrypoint.sh \
    && install -d -m 0700 -o ansible-manager -g ansible-manager \
        /opt/ansible-manager/data \
        /opt/ansible-manager/data/home \
        /opt/ansible-manager/data/home/.ssh \
    && chown -R ansible-manager:ansible-manager /opt/ansible-manager/data

ENV HOME=/opt/ansible-manager/data/home \
    TZ=Europe/Berlin

USER ansible-manager

EXPOSE 8080
STOPSIGNAL SIGTERM
VOLUME ["/opt/ansible-manager/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/api/v1/health >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
