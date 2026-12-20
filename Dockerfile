# syntax=docker/dockerfile:1

ARG GO_VERSION=1.26.11
ARG ALPINE_VERSION=3.21
ARG BUILDER_IMAGE=golang:${GO_VERSION}-alpine
ARG RUNTIME_IMAGE=alpine:${ALPINE_VERSION}

FROM --platform=$BUILDPLATFORM ${BUILDER_IMAGE} AS builder

ARG TARGETOS=linux
ARG TARGETARCH
ARG GOPROXY=https://proxy.golang.org,direct

WORKDIR /src

ENV CGO_ENABLED=0 \
    GOPROXY=${GOPROXY} \
    GOTOOLCHAIN=local

# 先拷贝模块清单以充分利用依赖缓存
COPY go.mod go.sum ./
COPY api/go.mod api/go.sum ./api/
RUN go mod download

# 拷贝源码并编译静态二进制
COPY . .
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/app .

FROM ${RUNTIME_IMAGE}

ARG ALPINE_MIRROR=""

RUN if [ -n "${ALPINE_MIRROR}" ]; then \
        sed -i "s|dl-cdn.alpinelinux.org|${ALPINE_MIRROR}|g" /etc/apk/repositories; \
    fi \
    && apk add --no-cache ca-certificates tzdata \
    && addgroup -S app \
    && adduser -S -G app app

ENV TZ=Asia/Shanghai

WORKDIR /app

COPY --from=builder /out/app /app/app
COPY --chown=app:app configs/config.yaml /app/configs/config.yaml

RUN mkdir -p /app/var/logs /app/uploads \
    && chown -R app:app /app

USER app

# HTTP / gRPC / WebSocket / Health
EXPOSE 8080 3000 4000 5000

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD nc -z 127.0.0.1 "${SERVER_HEALTH_PORT:-5000}" || exit 1

ENTRYPOINT ["/app/app"]
