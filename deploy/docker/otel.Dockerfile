FROM golang:1.26.12-bookworm AS shim-build
ARG VERSION
ARG BASE_VERSION
ARG BUILD_NUMBER
ARG COMMIT_HASH
ARG BUILD_DATE
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src
COPY VERSION go.mod go.sum* ./
COPY scripts/buildinfo.sh ./scripts/buildinfo.sh
COPY internal/buildinfo ./internal/buildinfo
COPY cmd/hugo-healthshim ./cmd/hugo-healthshim
COPY HUGO/reference/ssokit/ssokit ./HUGO/reference/ssokit/ssokit

RUN chmod +x ./scripts/buildinfo.sh \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
      go build -trimpath -ldflags "-s -w $(./scripts/buildinfo.sh --ldflags)" -o /out/hugo-healthshim ./cmd/hugo-healthshim

FROM otel/opentelemetry-collector-contrib:0.123.0 AS collector

FROM alpine:3.21
ARG VERSION=0.1.0.0.dev
ARG COMMIT_HASH=dev
ARG BUILD_DATE=1970-01-01T00:00:00Z
LABEL org.opencontainers.image.title="hugo-otel-collector" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

RUN addgroup -g 10001 -S otel \
 && adduser -u 10001 -S -G otel -H -D otel \
 && mkdir -p /etc/hugo/otel /var/lib/hugo/otel \
 && chmod 0777 /var/lib/hugo/otel

COPY --from=collector /otelcol-contrib /usr/local/bin/otelcol-contrib
COPY --from=collector /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=shim-build /out/hugo-healthshim /usr/local/bin/hugo-healthshim
COPY deploy/compose/otel/collector.yaml /etc/hugo/otel/collector.yaml
COPY deploy/compose/otel/entrypoint.sh /usr/local/bin/hugo-otel-entrypoint
RUN chmod +x /usr/local/bin/hugo-otel-entrypoint

ENV LISTEN_ADDR=":8080" \
    SERVICE_NAME="hugo-otel-collector" \
    UPSTREAM_URL="http://127.0.0.1:4318" \
    UPSTREAM_HEALTH_URL="http://127.0.0.1:13133/" \
    OTEL_CONFIG_PATH="/etc/hugo/otel/collector.yaml" \
    OTEL_OUTPUT_DIR="/var/lib/hugo/otel"

EXPOSE 4317 4318 8080
ENTRYPOINT ["/usr/local/bin/hugo-otel-entrypoint"]
