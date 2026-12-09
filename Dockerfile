# syntax=docker/dockerfile:1

FROM golang:1.25-bookworm AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=container
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/mailops ./cmd/mailops

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tini \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 10001 mailops \
    && useradd --uid 10001 --gid 10001 --home-dir /var/lib/mailops --shell /usr/sbin/nologin --create-home mailops \
    && chmod 0750 /var/lib/mailops \
    && rm -rf /etc/codex

COPY --from=builder /out/mailops /usr/local/bin/mailops

ENV MAILOPS_DATA_DIR=/var/lib/mailops/data \
    MAILOPS_LISTEN_ADDR=0.0.0.0:10971 \
    HOME=/var/lib/mailops

VOLUME ["/var/lib/mailops"]
USER 10001:10001
WORKDIR /var/lib/mailops
EXPOSE 10971

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/mailops"]
CMD ["serve"]
