FROM golang:1.26.12-bookworm AS build
ARG VERSION
ARG BASE_VERSION
ARG BUILD_NUMBER
ARG COMMIT_HASH
ARG BUILD_DATE

WORKDIR /src
COPY VERSION go.mod go.sum* ./
COPY scripts/buildinfo.sh ./scripts/buildinfo.sh
COPY internal/buildinfo ./internal/buildinfo
COPY cmd/hugo-healthshim ./cmd/hugo-healthshim

RUN chmod +x ./scripts/buildinfo.sh \
 && test "$(./scripts/buildinfo.sh --version)" = "$VERSION" \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(./scripts/buildinfo.sh --ldflags)" -o /out/hugo-healthshim ./cmd/hugo-healthshim

FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION
ARG COMMIT_HASH
ARG BUILD_DATE
LABEL org.opencontainers.image.title="hugo-healthshim" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

COPY --from=build /out/hugo-healthshim /usr/local/bin/hugo-healthshim
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/hugo-healthshim"]
