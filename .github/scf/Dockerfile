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
	&& apt-get install --yes --no-install-recommends ca-certificates curl \
	&& rm -rf /var/lib/apt/lists/*
COPY --from=build /out/shinona /usr/local/bin/shinona

# The server refuses to listen on anything but a loopback address, because the
# front end is expected to reach it through the same host. A function instance
# runs one process, so the database lives beside it.
RUN mkdir -p /data
ENV SHINONA_ADDR=127.0.0.1:8780
ENV SHINONA_DATABASE=/data/shinona.db
VOLUME ["/data"]
EXPOSE 8780

# Every API route needs a signed-in account, so a reply of any status proves
# that the process is listening and routing.
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=3 \
	CMD curl --silent --output /dev/null "http://127.0.0.1:8780/api/v1/mode"

ENTRYPOINT ["/usr/local/bin/shinona"]