# syntax=docker/dockerfile:1.7

ARG GO_VERSION=1.27.5
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS go-builder

WORKDIR /src
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

FROM go-builder AS api-build
ARG TARGETOS
ARG TARGETARCH
ARG BUILD_VERSION=dev
ARG BUILD_COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Version=${BUILD_VERSION} -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Commit=${BUILD_COMMIT}" \
    -o /out/api ./cmd/api

FROM go-builder AS marketdata-build
ARG TARGETOS
ARG TARGETARCH
ARG BUILD_VERSION=dev
ARG BUILD_COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Version=${BUILD_VERSION} -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Commit=${BUILD_COMMIT}" \
    -o /out/marketdata ./cmd/marketdata

FROM go-builder AS realtime-build
ARG TARGETOS
ARG TARGETARCH
ARG BUILD_VERSION=dev
ARG BUILD_COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Version=${BUILD_VERSION} -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Commit=${BUILD_COMMIT}" \
    -o /out/realtime ./cmd/realtime

FROM go-builder AS alertworker-build
ARG TARGETOS
ARG TARGETARCH
ARG BUILD_VERSION=dev
ARG BUILD_COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Version=${BUILD_VERSION} -X github.com/goodaarzii/Chirypto/internal/platform/buildinfo.Commit=${BUILD_COMMIT}" \
    -o /out/alertworker ./cmd/alertworker

FROM go-builder AS healthprobe-build
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false -o /out/healthprobe ./cmd/healthprobe

FROM go-builder AS migrator-build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /goose-build
# Keep Goose on patched crypto and networking dependencies without changing the application module.
RUN go mod init example.com/chirypto-migrator && \
    go mod edit -require=github.com/pressly/goose/v3@v3.30.2 \
        -require=golang.org/x/crypto@v0.62.0 \
        -require=golang.org/x/net@v0.65.0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p /out && \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} CGO_ENABLED=0 \
    go build -mod=mod -trimpath -o /out/goose github.com/pressly/goose/v3/cmd/goose

FROM go-builder AS nats-bootstrap-build
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -buildvcs=false -o /out/nats-bootstrap ./cmd/natsbootstrap

FROM go-builder AS container-test-build
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go test -c -trimpath -o /out/compose-e2e.test ./internal/e2e

FROM ${RUNTIME_IMAGE} AS runtime-base
USER 65532:65532

FROM runtime-base AS api
COPY --from=api-build --chown=65532:65532 /out/api /usr/local/bin/api
COPY --from=healthprobe-build --chown=65532:65532 /out/healthprobe /usr/local/bin/healthprobe
EXPOSE 8080 9093
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthprobe", "http://127.0.0.1:8080/health/ready"]
ENTRYPOINT ["/usr/local/bin/api"]

FROM runtime-base AS marketdata
COPY --from=marketdata-build --chown=65532:65532 /out/marketdata /usr/local/bin/marketdata
COPY --from=healthprobe-build --chown=65532:65532 /out/healthprobe /usr/local/bin/healthprobe
EXPOSE 8081 9090 9091
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthprobe", "http://127.0.0.1:8081/health/ready"]
ENTRYPOINT ["/usr/local/bin/marketdata"]

FROM runtime-base AS realtime
COPY --from=realtime-build --chown=65532:65532 /out/realtime /usr/local/bin/realtime
COPY --from=healthprobe-build --chown=65532:65532 /out/healthprobe /usr/local/bin/healthprobe
EXPOSE 8082 9092
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthprobe", "http://127.0.0.1:8082/health/ready"]
ENTRYPOINT ["/usr/local/bin/realtime"]

FROM runtime-base AS alertworker
COPY --from=alertworker-build --chown=65532:65532 /out/alertworker /usr/local/bin/alertworker
COPY --from=healthprobe-build --chown=65532:65532 /out/healthprobe /usr/local/bin/healthprobe
EXPOSE 8083 9094
HEALTHCHECK --interval=10s --timeout=3s --start-period=30s --retries=3 CMD ["/usr/local/bin/healthprobe", "http://127.0.0.1:8083/health/ready"]
ENTRYPOINT ["/usr/local/bin/alertworker"]

FROM runtime-base AS migrator
COPY --from=migrator-build --chown=65532:65532 /out/goose /usr/local/bin/goose
COPY --chown=65532:65532 db/migrations /migrations
ENTRYPOINT ["/usr/local/bin/goose"]
CMD ["-dir", "/migrations/app", "up"]

FROM runtime-base AS nats-bootstrap
COPY --from=nats-bootstrap-build --chown=65532:65532 /out/nats-bootstrap /usr/local/bin/nats-bootstrap
ENTRYPOINT ["/usr/local/bin/nats-bootstrap"]

FROM runtime-base AS container-test
COPY --from=container-test-build --chown=65532:65532 /out/compose-e2e.test /usr/local/bin/compose-e2e.test
ENTRYPOINT ["/usr/local/bin/compose-e2e.test"]
CMD ["-test.v", "-test.count=1"]