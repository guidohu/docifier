# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS frontend
WORKDIR /src
COPY web/package.json web/package-lock.json ./web/
RUN --mount=type=cache,target=/root/.npm \
    cd web && npm ci
COPY web ./web
RUN cd web && npm run build

FROM golang:1.27-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY . .
# Overwrite the committed dist/ with a fresh build from the frontend stage,
# so the image always reflects current /web source rather than whatever was
# last committed (the committed copy exists only so a plain `go build`
# works for people without Node installed).
COPY --from=frontend /src/internal/webui/dist ./internal/webui/dist
# cgo is required by go-sqlite3. -trimpath/-s -w keep the binary reproducible
# and small (no local paths, no debug symbols).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /out/docifier ./cmd/docifier

FROM debian:bookworm-slim

# Unprivileged runtime user with a fixed UID/GID, so that bind-mounted
# host directories can be chowned to match (see docker-compose.yml). No login
# shell, no password.
ARG UID=10001
ARG GID=10001
RUN apt-get update && apt-get install -y --no-install-recommends \
    libstdc++6 \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system --gid ${GID} docifier \
    && useradd --system --uid ${UID} --gid ${GID} \
        --home-dir /home/docifier --create-home --shell /usr/sbin/nologin docifier \
    && mkdir -p /data/users /data/db \
    && chown -R docifier:docifier /data

# Owned by root and not writable by the runtime user: the process cannot
# modify its own binary.
COPY --from=build /out/docifier /usr/local/bin/docifier

ENV HOME=/home/docifier
WORKDIR /data
USER docifier:docifier

# Named volumes mounted here inherit the ownership set above.
VOLUME ["/data/db"]
EXPOSE 8787
ENTRYPOINT ["docifier"]
