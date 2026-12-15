#!/bin/sh
# Container startup shim for hugo-web: stamps /healthz JSON and X-Hugo-Version /
# X-Hugo-Commit headers from /etc/hugo/buildinfo.env without reading git at runtime.
set -eu

# shellcheck disable=SC1091
. /etc/hugo/buildinfo.env

if [ -z "${COMMIT_HASH:-}" ] || [ "$COMMIT_HASH" = "unknown" ]; then
  SHORT_HASH="dev"
  COMMIT_OUT="unknown"
else
  COMMIT_OUT="$COMMIT_HASH"
  SHORT_HASH="$(printf '%s' "$COMMIT_HASH" | cut -c1-9)"
fi

STARTED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
HOST="$(hostname 2>/dev/null | tr -d '"\\'\''\r\n' || printf 'unknown')"
ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) ARCH="$ARCH_RAW" ;;
esac
RUNTIME="nginx/${NGINX_VERSION:-1.27}"

HEALTHZ_JSON="$(printf '{"status":"ok","service":"hugo-web","version":"%s","baseVersion":"%s","build":"%s","hash":"%s","shortHash":"%s","commit":"%s","buildDate":"%s","buildTime":"%s","runtime":"%s","os":"linux/%s","hostname":"%s","startedAt":"%s","uptimeSec":"0"}' \
  "$VERSION" "$BASE_VERSION" "$BUILD_NUMBER" "$COMMIT_OUT" "$SHORT_HASH" "$COMMIT_OUT" "$BUILD_DATE" "$BUILD_DATE" "$RUNTIME" "$ARCH" "$HOST" "$STARTED_AT")"

cat <<NGINX_CONF >/etc/nginx/conf.d/default.conf
server {
    listen 8080;
    server_name _;
    server_tokens off;
    root /usr/share/nginx/html;
    index index.html;

    add_header X-Hugo-Version "${VERSION}" always;
    add_header X-Hugo-Commit "${SHORT_HASH}" always;

    location = /healthz {
        access_log off;
        if (\$request_method !~ ^(GET|HEAD)\$) {
            return 405;
        }
        default_type application/json;
        add_header X-Hugo-Version "${VERSION}" always;
        add_header X-Hugo-Commit "${SHORT_HASH}" always;
        add_header Cache-Control "no-store" always;
        return 200 '${HEALTHZ_JSON}';
    }

    error_page 405 = @method_not_allowed;
    location @method_not_allowed {
        internal;
        default_type application/problem+json;
        add_header Allow "GET, HEAD" always;
        add_header X-Hugo-Version "${VERSION}" always;
        add_header X-Hugo-Commit "${SHORT_HASH}" always;
        add_header Cache-Control "no-store" always;
        return 405 '{"type":"about:blank","title":"Method Not Allowed","status":405,"code":"METHOD_NOT_ALLOWED","detail":"only GET and HEAD are allowed on /healthz"}';
    }

    location /assets/ {
        add_header X-Hugo-Version "${VERSION}" always;
        add_header X-Hugo-Commit "${SHORT_HASH}" always;
        add_header Cache-Control "public, max-age=31536000, immutable" always;
        try_files \$uri =404;
    }

    location / {
        add_header X-Hugo-Version "${VERSION}" always;
        add_header X-Hugo-Commit "${SHORT_HASH}" always;
        add_header Cache-Control "no-cache" always;
        try_files \$uri \$uri/ /index.html;
    }
}
NGINX_CONF
