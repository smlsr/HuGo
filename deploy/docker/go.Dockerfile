# Parameterized Go service image following docs/spec/VERSIONING.md V8.9.
# Build with:
#   docker build -f deploy/docker/go.Dockerfile \
#     --build-arg BIN=hugo-cloud \
#     --build-arg VERSION=... --build-arg BASE_VERSION=... \
#     --build-arg BUILD_NUMBER=... --build-arg COMMIT_HASH=... \
#     --build-arg BUILD_DATE=... .
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm AS build

SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

ARG BIN=hugo-cloud
ARG VERSION=0.1.0.0.dev
ARG BASE_VERSION=0.1.0
ARG BUILD_NUMBER=0
ARG COMMIT_HASH=unknown
ARG BUILD_DATE=1970-01-01T00:00:00Z
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

# Build context is allow-listed by deploy/docker/go.Dockerfile.dockerignore
# (VERSION, go.mod, go.sum, scripts/buildinfo.sh, api/, db/, config/casbin/,
# seed/, internal/, pkg/, cmd/, fixtures/data/), so optional directories such
# as seed/ are included automatically once created without breaking builds.
COPY . .

RUN --mount=type=cache,id=hugo-go-mod,target=/go/pkg/mod \
    --mount=type=cache,id=hugo-go-build,target=/root/.cache/go-build \
    chmod +x ./scripts/buildinfo.sh \
 && case "${BIN}" in \
      hugo-cloud|hugod|hugo-boxd|hugo-fakes|hugo-healthshim) ;; \
      *) echo "error: unsupported BIN '${BIN}' (expected hugo-cloud, hugod, hugo-boxd, hugo-fakes, or hugo-healthshim)" >&2; exit 2 ;; \
    esac \
 && printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$' \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && target_arch="${TARGETARCH:-$(go env GOARCH)}" \
 && mkdir -p /out/usr/local/bin /out/app \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${target_arch}" \
      go build -trimpath -ldflags "-s -w $(./scripts/buildinfo.sh --ldflags)" \
      -o /out/usr/local/bin/app "./cmd/${BIN}" \
 && if [ "${BIN}" != "app" ]; then \
      ln -s app "/out/usr/local/bin/${BIN}"; \
    fi \
 && case "${BIN}" in \
      hugo-fakes) \
        if [ -d ./fixtures/data ]; then \
          mkdir -p /out/app/fixtures && cp -R ./fixtures/data /out/app/fixtures/data; \
        fi ;; \
      hugo-cloud|hugod) \
        if [ -d ./config/casbin ]; then \
          mkdir -p /out/app/config && cp -R ./config/casbin /out/app/config/casbin; \
        fi; \
        if [ -d ./seed/manifests ]; then \
          mkdir -p /out/app/seed && cp -R ./seed/manifests /out/app/seed/manifests; \
        fi ;; \
    esac

FROM gcr.io/distroless/static-debian12:nonroot

ARG BIN=hugo-cloud
ARG VERSION=0.1.0.0.dev
ARG COMMIT_HASH=dev
ARG BUILD_DATE=1970-01-01T00:00:00Z

LABEL org.opencontainers.image.title="${BIN}" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

WORKDIR /app
COPY --from=build /out/usr/local/bin/ /usr/local/bin/
COPY --from=build /out/app /app

EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/app"]
