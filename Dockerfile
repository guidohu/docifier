# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS frontend
WORKDIR /src
COPY web/package.json web/package-lock.json ./web/
RUN cd web && npm ci
COPY web ./web
RUN cd web && npm run build

FROM golang:1.27-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# Overwrite the committed dist/ with a fresh build from the frontend stage,
# so the image always reflects current /web source rather than whatever was
# last committed (the committed copy exists only so a plain `go build`
# works for people without Node installed).
COPY --from=frontend /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=1 go build -o /out/docifier ./cmd/docifier

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    libstdc++6 \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/docifier /usr/local/bin/docifier
RUN mkdir -p /data/upload /data/archive /data/db

EXPOSE 8787
ENTRYPOINT ["docifier"]
