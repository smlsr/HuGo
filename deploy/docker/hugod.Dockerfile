# hugod local daemon container image (INF-HUGOD-SKELETON, VERSIONING.md).
# Bundles stamped /usr/local/bin/hugod and /usr/local/bin/hugo so operators and
# Verify scripts can run `docker compose exec hugod hugo --socket /run/hugo/hugod.sock version`.
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm AS build

SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

ARG VERSION=0.1.0.0.dev
ARG BASE_VERSION=0.1.0
ARG BUILD_NUMBER=0
ARG COMMIT_HASH=unknown
ARG BUILD_DATE=1970-01-01T00:00:00Z
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

COPY . .

RUN chmod +x ./scripts/buildinfo.sh \
 && printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$' \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && target_arch="${TARGETARCH:-$(go env GOARCH)}" \
 && ldflags="-s -w $(./scripts/buildinfo.sh --ldflags)" \
 && mkdir -p /out/usr/local/bin /out/app /out/run/hugo /out/data \
 && chmod 0700 /out/run/hugo /out/data \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${target_arch}" \
      go build -trimpath -ldflags "${ldflags}" -o /out/usr/local/bin/hugod ./cmd/hugod \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${target_arch}" \
      go build -trimpath -ldflags "${ldflags}" -o /out/usr/local/bin/hugo ./cmd/hugo \
 && if [ -d ./config/casbin ]; then \
      mkdir -p /out/app/config && cp -R ./config/casbin /out/app/config/casbin; \
    fi \
 && if [ -d ./seed/manifests ]; then \
      mkdir -p /out/app/seed && cp -R ./seed/manifests /out/app/seed/manifests; \
    fi

FROM gcr.io/distroless/static-debian12:nonroot

ARG VERSION=0.1.0.0.dev
ARG COMMIT_HASH=unknown
ARG BUILD_DATE=1970-01-01T00:00:00Z

LABEL org.opencontainers.image.title="hugod" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

ENV HUGO_DATA_DIR=/data \
    HUGOD_SOCKET=/run/hugo/hugod.sock \
    HUGOD_LISTEN_ADDR=127.0.0.1:7717

WORKDIR /app
COPY --from=build /out/usr/local/bin/ /usr/local/bin/
COPY --from=build /out/app /app
COPY --from=build --chown=65532:65532 /out/run/hugo /run/hugo
COPY --from=build --chown=65532:65532 /out/data /data

HEALTHCHECK --interval=5s --timeout=3s --start-period=3s --retries=10 \
  CMD ["/usr/local/bin/hugod", "--healthcheck"]

ENTRYPOINT ["/usr/local/bin/hugod"]
CMD ["serve"]
