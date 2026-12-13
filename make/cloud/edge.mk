.PHONY: cloud-ip set-domain

cloud-ip: ## Reserve or read the edge static IPv4 for ENV=<env> and print the DNS A record for SITE_DOMAIN=<host>
	@set -euo pipefail; \
	args=(--env "$${ENV:-dev}"); \
	if [ -n "$${SITE_DOMAIN:-}" ]; then args+=(--site-domain "$${SITE_DOMAIN}"); fi; \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${OPERATOR_EMAIL:-}" ]; then args+=(--operator-email "$${OPERATOR_EMAIL}"); fi; \
	if [ -n "$${EXPECTED_EDGE_IP:-}" ]; then args+=(--expected-ip "$${EXPECTED_EDGE_IP}"); fi; \
	if [ -n "$${IMPERSONATE_SA:-}" ]; then args+=(--impersonate-sa "$${IMPERSONATE_SA}"); fi; \
	if [ "$${NO_IMPERSONATE:-0}" = "1" ]; then args+=(--no-impersonate); fi; \
	if [ -n "$${TF_ENVS_DIR:-}" ]; then args+=(--tf-envs-dir "$${TF_ENVS_DIR}"); fi; \
	if [ "$${DRY_RUN:-0}" = "1" ]; then args+=(--dry-run); fi; \
	bash scripts/cloud/provision-edge-ip.sh "$${args[@]}"

set-domain: ## Move ENV=<env> to SITE_DOMAIN=<host>: certificate, load balancer hosts, Helm URLs/CORS/OIDC, then readiness
	@set -euo pipefail; \
	args=(--env "$${ENV:-}" --site-domain "$${SITE_DOMAIN:-}"); \
	if [ -z "$${ENV:-}" ] || [ -z "$${SITE_DOMAIN:-}" ]; then \
		echo "usage: make set-domain ENV=<env> SITE_DOMAIN=<host> [PROJECT=<gcp-project-id>] [REGION=<region>] [REL=latest] [DNS_WAIT_SEC=0] [DRY_RUN=0|1]" >&2; \
		exit 2; \
	fi; \
	if [ -n "$${PROJECT:-}" ]; then args+=(--project "$${PROJECT}"); fi; \
	if [ -n "$${REGION:-}" ]; then args+=(--region "$${REGION}"); fi; \
	if [ -n "$${REL:-}" ]; then args+=(--rel "$${REL}"); fi; \
	if [ -n "$${DNS_WAIT_SEC:-}" ]; then args+=(--wait-dns "$${DNS_WAIT_SEC}"); fi; \
	if [ "$${DRY_RUN:-0}" = "1" ]; then args+=(--dry-run); fi; \
	bash scripts/deploy/set-domain.sh --make-bin "$(MAKE)" "$${args[@]}"
