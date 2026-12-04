FROM golang:1.26-bookworm AS builder
WORKDIR /app

ARG APK_MIRROR_ARG
RUN if [ -n "$APK_MIRROR_ARG" ]; then \
        sed -i "s@deb.debian.org@${APK_MIRROR_ARG}@g" /etc/apt/sources.list.d/debian.sources; \
    fi && apt-get update && apt-get install -y --no-install-recommends build-essential git curl libsqlite3-dev

COPY go.mod go.sum ./
COPY third_party/anydoc-go/go.mod third_party/anydoc-go/go.mod
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/download cmd/download
RUN go run cmd/download/duckdb/duckdb.go
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod bash ./scripts/copy-licenses.sh /license-bundle

ARG VERSION_ARG
ARG COMMIT_ID_ARG
ARG BUILD_TIME_ARG
ARG WITH_ANYDOC=1
ENV VERSION=${VERSION_ARG} COMMIT_ID=${COMMIT_ID_ARG} BUILD_TIME=${BUILD_TIME_ARG}
ENV RUSTUP_HOME=/usr/local/rustup CARGO_HOME=/usr/local/cargo
ENV PATH=/usr/local/cargo/bin:$PATH
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/usr/local/cargo/git \
    if [ "$WITH_ANYDOC" = "1" ]; then \
        curl --proto '=https' --tlsv1.2 -fsS https://sh.rustup.rs \
          | sh -s -- -y --profile minimal --default-toolchain stable && \
        ./scripts/build-anydoc-lib.sh; \
    fi
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    export GO_VERSION="$(go version)"; \
    if [ "$WITH_ANYDOC" = "1" ]; then \
        make build-prod GO_BUILD_TAGS=anydoc; \
    else \
        make build-prod; \
    fi
RUN --mount=type=cache,target=/go/pkg/mod cp -r /go/pkg/mod/github.com/yanyiwu/ /app/yanyiwu/

FROM debian:12.12-slim
WORKDIR /app
ARG APK_MIRROR_ARG
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && \
    if [ -n "$APK_MIRROR_ARG" ]; then \
        sed -i "s@deb.debian.org@${APK_MIRROR_ARG}@g" /etc/apt/sources.list.d/debian.sources; \
    fi && \
    apt-get update && \
    apt-get install -y --no-install-recommends curl ffmpeg gosu libsqlite3-0 libstdc++6 qpdf tzdata && \
    rm -rf /var/lib/apt/lists/* && \
    useradd --create-home --shell /usr/sbin/nologin appuser && mkdir -p /data/files && \
    chown appuser:appuser /data/files
COPY --from=builder /app/config ./config
COPY --from=builder /app/migrations ./migrations
COPY --from=builder --chown=appuser:appuser /root/.duckdb /home/appuser/.duckdb
COPY --from=builder /app/yanyiwu/ /go/pkg/mod/github.com/yanyiwu/
COPY --from=builder /app/knowledge-base-core /usr/local/bin/knowledge-base-core
COPY --from=builder /license-bundle/ /app/
COPY --chmod=755 scripts/docker-entrypoint.sh /usr/local/bin/entrypoint
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/entrypoint"]
CMD ["knowledge-base-core", "serve"]
