# syntax=docker/dockerfile:1.7

FROM golang:1.26.3-bookworm AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w" \
      -o /out/ts-restic-buddy ./cmd/ts-restic-buddy

FROM alpine:3.22

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 65532 app \
    && adduser -S -D -H -h /nonexistent -u 65532 -G app app \
    && mkdir -p /etc/ts-restic-buddy /var/lib/ts-restic-buddy/state /var/lib/ts-restic-buddy/data \
    && chown -R app:app /etc/ts-restic-buddy /var/lib/ts-restic-buddy

COPY --from=build /out/ts-restic-buddy /usr/local/bin/ts-restic-buddy
COPY config.docker.example.json /etc/ts-restic-buddy/config.example.json

USER app:app
VOLUME ["/var/lib/ts-restic-buddy"]
EXPOSE 8000

ENTRYPOINT ["/usr/local/bin/ts-restic-buddy"]
CMD ["-config", "/etc/ts-restic-buddy/config.json"]
