# Runbook: Revoke a Plugin

- **Audience:** Publishers, org admins, and platform operators
- **Scope:** Emergency revocation of a malicious, broken, or vulnerable plugin version or compromised publisher signing key
- **Related specs:** [`docs/spec/EXTENSIONS.md`](../spec/EXTENSIONS.md), [`docs/spec/SCREENS.md`](../spec/SCREENS.md) (`S13`, `S28`), [`docs/spec/SEED.md`](../spec/SEED.md)

## When to Use

- A published `.hugoplugin` version contains a security vulnerability, malicious script, or unexpected permission expansion.
- A publisher's Ed25519 signing key is lost or compromised.

## Procedure: Revoke a Plugin Version

1. **Via Web UI (`S28 Publisher console`, `/portal/publisher`):**
   - Sign in as the publisher owner (or platform operator) and locate the plugin (for example, `acme/acme-crm`).
   - Select the compromised SemVer release and click `version-revoke`.
   - Enter a clear revocation reason (recorded in `audit_events` and shown to users).
2. **Via OpenAPI endpoint (`revokeRegistryVersion`):**

```bash
curl -fsS -X POST \
  -H "Authorization: Bearer ${HUGO_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"reason":"CVE remediation — upgrade to patched release"}' \
  "${API_URL}/api/v1/registry/plugins/${PLUGIN_NAME}/versions/${PLUGIN_VERSION}/revoke"
```

3. **Verify revocation behavior:**
   - `GET /api/v1/registry/plugins/{name}/versions` lists the version as revoked.
   - New installations via `S13` (`/plugins`) or `hugo plugin install <name> --version <ver>` fail closed, refusing to install the revoked version.
   - Existing bots surface an upgrade/removal notice and block unapproved script execution (`skill_script_approvals`).

## Procedure: Rotate or Revoke a Compromised Publisher Signing Key

1. Generate and register a replacement Ed25519 key via `S28` (`publisher-key-add`) or CLI:

```bash
hugo plugin key add --publisher "${PUBLISHER_ID}"
```

2. Revoke all versions signed exclusively by the compromised key.
3. Re-pack, sign, and publish clean releases with the replacement key:

```bash
hugo plugin validate ./path/to/plugin --require-signature
hugo plugin pack ./path/to/plugin --publisher "${PUBLISHER_ID}" --out ./dist
hugo plugin publish ./dist/plugin.hugoplugin --publisher "${PUBLISHER_ID}"
```

4. Confirm `S20 Activity and audit` (`/audit`) contains the immutable revocation and key-update records.
