# HUGO companion computer image (BOX-IMAGE, docs/spec/INFRA.md, docs/spec/VERSIONING.md).
# One image serves every computer provider (Docker, Fly, E2B) and carries
# hugo-boxd, a headless hugod, Xvfb, fluxbox, Chromium with managed policy,
# xdotool, x11vnc, fonts, Node, Python (+ venv), Bash, git, and bubblewrap.
#
# Build with:
#   docker build -f images/computer/Dockerfile \
#     --build-arg VERSION=... --build-arg BASE_VERSION=... \
#     --build-arg BUILD_NUMBER=... --build-arg COMMIT_HASH=... \
#     --build-arg BUILD_DATE=... .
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
 && test "$(./scripts/buildinfo.sh --version)" = "${VERSION}" \
 && build_env="$(./scripts/buildinfo.sh --env)" \
 && bi_base="$(awk -F= '$1 == "BASE_VERSION" { print $2; exit }' <<<"${build_env}")" \
 && bi_build="$(awk -F= '$1 == "BUILD_NUMBER" { print $2; exit }' <<<"${build_env}")" \
 && bi_commit="$(awk -F= '$1 == "COMMIT_HASH" { print $2; exit }' <<<"${build_env}")" \
 && bi_date="$(awk -F= '$1 == "BUILD_DATE" { print $2; exit }' <<<"${build_env}")" \
 && test "${BASE_VERSION}" = "${bi_base}" \
 && if [ "${bi_commit}" = "unknown" ]; then bi_short="dev"; else bi_short="${bi_commit:0:9}"; fi \
 && target_arch="${TARGETARCH:-$(go env GOARCH)}" \
 && ldflags="-s -w $(./scripts/buildinfo.sh --ldflags)" \
 && mkdir -p /out/usr/local/bin /out/etc/hugo \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${target_arch}" \
      go build -trimpath -ldflags "${ldflags}" -o /out/usr/local/bin/hugo-boxd ./cmd/hugo-boxd \
 && GOTOOLCHAIN=local CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${target_arch}" \
      go build -trimpath -ldflags "${ldflags}" -o /out/usr/local/bin/hugod ./cmd/hugod \
 && printf '{"name":"computer-image","version":"%s","baseVersion":"%s","build":"%s","commit":"%s","shortHash":"%s","buildDate":"%s","items":["hugo-boxd","hugod","chromium","xvfb","fluxbox","xdotool","x11vnc","bubblewrap","nodejs","python3","bash","git"]}\n' \
      "${VERSION}" "${bi_base}" "${bi_build}" "${bi_commit}" "${bi_short}" "${bi_date}" \
      > /out/etc/hugo/bundle.json

FROM debian:bookworm-slim

SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

ARG VERSION=0.1.0.0.dev
ARG BASE_VERSION=0.1.0
ARG BUILD_NUMBER=0
ARG COMMIT_HASH=unknown
ARG BUILD_DATE=1970-01-01T00:00:00Z

LABEL org.opencontainers.image.title="hugo-computer" \
      org.opencontainers.image.description="HUGO companion computer image (Debian, Xvfb, Chromium, hugo-boxd, headless hugod)" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

RUN DEBIAN_FRONTEND=noninteractive apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      bash \
      bubblewrap \
      ca-certificates \
      chromium \
      curl \
      dbus-x11 \
      fluxbox \
      fonts-dejavu-core \
      fonts-liberation \
      fonts-noto-color-emoji \
      git \
      nodejs \
      npm \
      procps \
      python3 \
      python3-pip \
      python3-venv \
      tini \
      x11vnc \
      xauth \
      xdotool \
      xvfb \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid 1000 hugo \
 && useradd --uid 1000 --gid 1000 --home-dir /home/hugo --create-home --shell /bin/bash hugo \
 && mkdir -p \
      /home/hugo/workspace \
      /home/hugo/workspace/downloads \
      /home/hugo/.hugo \
      /run/hugo \
      /etc/hugo \
      /etc/chromium/policies/managed \
      /etc/opt/chrome/policies/managed \
 && chmod 0700 /home/hugo/.hugo /run/hugo \
 && chown -R hugo:hugo /home/hugo /run/hugo

COPY --from=build /out/usr/local/bin/hugo-boxd /usr/local/bin/hugo-boxd
COPY --from=build /out/usr/local/bin/hugod /usr/local/bin/hugod
COPY --from=build /out/etc/hugo/bundle.json /etc/hugo/bundle.json
COPY images/computer/chrome-policy.json /etc/chromium/policies/managed/hugo-policy.json
COPY images/computer/chrome-policy.json /etc/opt/chrome/policies/managed/hugo-policy.json
COPY images/computer/start.sh /usr/local/bin/hugo-computer-start

RUN chmod 0755 /usr/local/bin/hugo-boxd /usr/local/bin/hugod /usr/local/bin/hugo-computer-start \
 && chmod 0644 /etc/hugo/bundle.json \
      /etc/chromium/policies/managed/hugo-policy.json \
      /etc/opt/chrome/policies/managed/hugo-policy.json

ENV HOME=/home/hugo \
    USER=hugo \
    HUGO_HOME=/home/hugo \
    HUGO_WORKSPACE=/home/hugo/workspace \
    HUGO_DATA_DIR=/home/hugo/.hugo \
    HUGOD_SOCKET=/run/hugo/hugod.sock \
    HUGOD_LISTEN_ADDR=127.0.0.1:7717 \
    HUGO_BOXD_LISTEN=0.0.0.0:7718 \
    CHROME_BIN=/usr/bin/chromium

USER hugo
WORKDIR /home/hugo

EXPOSE 7718

HEALTHCHECK --interval=5s --timeout=3s --start-period=5s --retries=6 \
  CMD ["curl", "-fsS", "http://127.0.0.1:7718/healthz"]

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/hugo-computer-start"]
