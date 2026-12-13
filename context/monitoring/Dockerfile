# Build a static binary. Pin the Go minor and, before deployment, the image
# digest. CGO is disabled because the SQLite driver is pure Go.
ARG GO_VERSION=1.27.5
FROM golang:${GO_VERSION}-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/monitoring ./cmd/monitoring

FROM alpine:3.24

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S -g 10001 monitoring \
    && adduser -S -D -H -u 10001 -G monitoring monitoring

COPY --from=build /out/monitoring /usr/local/bin/monitoring

USER 10001:10001
EXPOSE 3002

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null "http://127.0.0.1:${MONITORING_PORT:-3002}/health" || exit 1

CMD ["monitoring", "serve"]
