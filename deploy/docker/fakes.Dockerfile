FROM golang:1.26-bookworm AS build
SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

WORKDIR /src

COPY VERSION go.mod go.su[m] ./
COPY scripts/buildinfo.sh ./scripts/buildinfo.sh
COPY api ./api
COPY db ./db
COPY internal ./internal
COPY pkg ./pkg
COPY cmd/hugo-fakes ./cmd/hugo-fakes
COPY fixtures/data ./fixtures/data
COPY HUGO/reference/ssokit/ssokit ./HUGO/reference/ssokit/ssokit

ARG VERSION
ARG BASE_VERSION
ARG BUILD_NUMBER
ARG COMMIT_HASH
ARG BUILD_DATE

RUN chmod +x ./scripts/buildinfo.sh \
 && printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$' \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(./scripts/buildinfo.sh --ldflags)" -o /out/hugo-fakes ./cmd/hugo-fakes

FROM gcr.io/distroless/static-debian12:nonroot

ARG VERSION=0.1.0.0.dev
ARG COMMIT_HASH=dev
ARG BUILD_DATE=1970-01-01T00:00:00Z

LABEL org.opencontainers.image.title="hugo-fakes" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

WORKDIR /app
COPY --from=build /out/hugo-fakes /usr/local/bin/hugo-fakes
COPY --from=build /src/fixtures/data /app/fixtures/data

EXPOSE 8080

HEALTHCHECK --interval=5s --timeout=3s --start-period=3s --retries=10 \
  CMD ["/usr/local/bin/hugo-fakes", "--healthcheck"]

ENTRYPOINT ["/usr/local/bin/hugo-fakes"]
