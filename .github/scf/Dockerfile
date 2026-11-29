# The SQLite driver uses cgo, so the image keeps the default toolchain and
# copies the dynamic libraries the binary links against.
FROM golang:1.26 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags "-s -w" -o /out/shinona ./cmd/shinona

FROM debian:trixie-slim

RUN apt-get update \
	&& apt-get install --yes --no-install-recommends ca-certificates curl socat \
	&& rm -rf /var/lib/apt/lists/*
COPY --from=build /out/shinona /usr/local/bin/shinona
COPY --chmod=0755 .github/scf/entrypoint.sh /usr/local/bin/entrypoint.sh

# A function instance owns one process, so the store keeps its data in MySQL
# and the image holds no state of its own.
ENV SHINONA_ADDR=127.0.0.1:8780
ENV SHINONA_PORT=9000
EXPOSE 9000

# Every API route needs a signed-in account, so a reply of any status proves
# that the process is listening and routing.
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=3 \
	CMD curl --silent --output /dev/null "http://127.0.0.1:${SHINONA_PORT}/api/v1/mode"

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]