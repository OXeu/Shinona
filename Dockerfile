# syntax=docker/dockerfile:1

FROM node:24-bookworm-slim AS web-build
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY common.lock.json ./
COPY tools/common.ts tools/compress-web.ts ./tools/
RUN node tools/common.ts --locked && cmp tools/common.ts .tmp/common/tools/bootstrap.ts
RUN --mount=type=cache,id=shinona-npm,target=/root/.npm,sharing=locked cd .tmp/common && npm ci --no-audit --no-fund
COPY web/package.json web/package-lock.json ./web/
RUN --mount=type=cache,id=shinona-npm,target=/root/.npm,sharing=locked npm --prefix web ci --no-audit --no-fund
COPY web/ ./web/
COPY internal/adapter/pigo/arrow-view.json ./internal/adapter/pigo/
# The SPA architecture check uses git ls-files to enumerate source files.
COPY .gitignore ./
RUN git init --quiet
RUN npm --prefix web run build
RUN cp -a "$(realpath .tmp/common)" /common && rm -rf /common/node_modules

FROM golang:1.27.4-bookworm AS backend-build
WORKDIR /app
COPY --from=web-build /common ./.tmp/common
COPY go.mod go.sum ./
RUN --mount=type=cache,id=shinona-gomod,target=/go/pkg/mod,sharing=locked go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web/*.go ./web/
COPY --from=web-build /app/web/dist ./web/dist
RUN --mount=type=cache,id=shinona-gomod,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,id=shinona-gobuild,target=/root/.cache/go-build,sharing=locked \
    CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build -tags embedweb -trimpath -ldflags "-s -w" -o /out/shinona ./cmd/shinona

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl tzdata && rm -rf /var/lib/apt/lists/*
RUN mkdir -p /data && chown 10001:10001 /data
COPY --from=backend-build /out/shinona /usr/local/bin/shinona
USER 10001:10001
ENV SHINONA_ADDR=0.0.0.0:8780 SHINONA_DATABASE=/data/shinona.db TZ=Asia/Shanghai
EXPOSE 8780
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 CMD curl --fail --silent --noproxy "*" http://127.0.0.1:8780/auth/session >/dev/null || exit 1
CMD ["/usr/local/bin/shinona"]
