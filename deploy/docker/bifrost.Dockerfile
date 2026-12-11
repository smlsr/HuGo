FROM golang:1.26.12-bookworm AS build
SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

ARG VERSION
ARG BASE_VERSION
ARG BUILD_NUMBER
ARG COMMIT_HASH
ARG BUILD_DATE

WORKDIR /src
COPY VERSION go.mod go.su[m] ./
COPY scripts/buildinfo.sh ./scripts/buildinfo.sh
COPY internal/buildinfo ./internal/buildinfo
COPY cmd/hugo-healthshim ./cmd/hugo-healthshim

RUN chmod +x ./scripts/buildinfo.sh \
 && printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$' \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(./scripts/buildinfo.sh --ldflags)" -o /out/hugo-healthshim ./cmd/hugo-healthshim

FROM maximhq/bifrost:v2.9.0@sha256:39bd5dd8eb9c827e23521d8814b7b620e68b6a85e5ba6c6f49f59180893870f5

ARG VERSION=0.1.0.0.dev
ARG COMMIT_HASH=dev
ARG BUILD_DATE=1970-01-01T00:00:00Z

LABEL org.opencontainers.image.title="hugo-bifrost" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

USER root
RUN apk add --no-cache curl \
 && mkdir -p /etc/hugo-bifrost

COPY --from=build /out/hugo-healthshim /usr/local/bin/hugo-healthshim
COPY deploy/compose/bifrost/entrypoint.sh /usr/local/bin/hugo-bifrost-entrypoint.sh
COPY deploy/compose/bifrost/config.json /etc/hugo-bifrost/config.json

RUN chmod 0755 /usr/local/bin/hugo-healthshim /usr/local/bin/hugo-bifrost-entrypoint.sh \
 && chmod 0644 /etc/hugo-bifrost/config.json

USER 1000:0
ENV APP_HOST=127.0.0.1 \
    APP_PORT=8081 \
    LISTEN=:8080 \
    SERVICE_NAME=hugo-bifrost
EXPOSE 8080

HEALTHCHECK --interval=5s --timeout=3s --start-period=15s --retries=20 \
  CMD ["/usr/local/bin/hugo-bifrost-entrypoint.sh", "--healthcheck"]

ENTRYPOINT ["/usr/local/bin/hugo-bifrost-entrypoint.sh"]
