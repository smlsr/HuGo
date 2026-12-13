FROM --platform=$BUILDPLATFORM node:22-alpine AS build
RUN apk add --no-cache bash git \
 && corepack enable \
 && corepack prepare pnpm@10.33.4 --activate

SHELL ["/usr/bin/env", "bash", "-euo", "pipefail", "-c"]

WORKDIR /src

COPY VERSION pnpm-workspace.yaml pnpm-lock.yaml ./
COPY scripts/buildinfo.sh ./scripts/buildinfo.sh
COPY tooling/buildinfo.mjs ./tooling/buildinfo.mjs
COPY apps/web/package.json ./apps/web/package.json
COPY packages/tokens/package.json ./packages/tokens/package.json
COPY packages/api-client-ts/package.json ./packages/api-client-ts/package.json

RUN --mount=type=cache,id=hugo-pnpm-store,target=/root/.local/share/pnpm/store \
    chmod +x ./scripts/buildinfo.sh \
 && pnpm install --frozen-lockfile --store-dir /root/.local/share/pnpm/store --filter web...

COPY packages/tokens ./packages/tokens
COPY packages/api-client-ts ./packages/api-client-ts
COPY apps/web/index.html apps/web/tsconfig.json apps/web/vite.config.ts ./apps/web/
COPY apps/web/public ./apps/web/public
COPY apps/web/src ./apps/web/src
# Optionally include .git metadata when present in local contexts; VERSION keeps
# COPY valid even when CI excludes .git via .dockerignore.
COPY VERSION .gi[t] /src/.git/

ARG VERSION=""
ARG BASE_VERSION=""
ARG BUILD_NUMBER=""
ARG COMMIT_HASH=""
ARG COMMIT=""
ARG BUILD_DATE=""
ARG BUILD_TIME=""

RUN git config --global --add safe.directory '*' \
 && if [ ! -f /src/.git/HEAD ]; then rm -rf /src/.git; fi \
 && export COMMIT_HASH="${COMMIT_HASH:-${COMMIT:-}}" \
 && export BUILD_DATE="${BUILD_DATE:-${BUILD_TIME:-}}" \
 && export BUILD_NUMBER="${BUILD_NUMBER:-}" \
 && if [ -n "${VERSION:-}" ]; then \
      test "$(scripts/buildinfo.sh --version)" = "$VERSION"; \
    else \
      VERSION="$(scripts/buildinfo.sh --version)"; \
      test "$(scripts/buildinfo.sh --version)" = "$VERSION"; \
    fi \
 && mkdir -p /out \
 && scripts/buildinfo.sh --env >/out/buildinfo.env \
 && set -a \
 && . /out/buildinfo.env \
 && set +a \
 && scripts/buildinfo.sh --json >/out/buildinfo.json \
 && pnpm --filter @hugo/tokens build \
 && pnpm --filter web build \
 && cp -R apps/web/dist /out/dist \
 && rm -rf /src/.git

FROM nginx:1.27-alpine

ARG VERSION="0.0.0.0.dev"
ARG COMMIT=""
ARG COMMIT_HASH="${COMMIT}"
ARG BUILD_TIME=""
ARG BUILD_DATE="${BUILD_TIME}"

LABEL org.opencontainers.image.title="hugo-web" \
      org.opencontainers.image.source="https://github.com/smlsr/HuGo" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT_HASH}" \
      org.opencontainers.image.created="${BUILD_DATE}"

COPY --from=build /out/dist /usr/share/nginx/html
COPY --from=build /out/buildinfo.env /etc/hugo/buildinfo.env
COPY --from=build /out/buildinfo.json /etc/hugo/buildinfo.json
COPY deploy/docker/web-entrypoint.sh /docker-entrypoint.d/40-hugo-healthz.sh
RUN chmod +x /docker-entrypoint.d/40-hugo-healthz.sh

EXPOSE 8080

HEALTHCHECK --interval=5s --timeout=3s --start-period=3s --retries=10 \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
