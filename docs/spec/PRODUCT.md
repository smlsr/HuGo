# PRODUCT

**Problem.** People want AI teammates that do real work in their apps, keep working when the laptop is closed, and stay under their control and on their infrastructure. The closed products (GrokBot and peers) run only on the vendor's cloud and models.

**Users.** Individuals and small teams (owner, admin, member, viewer, approver); organization admins (SSO, policies, private registry); plugin publishers; inference-only API customers; platform operators.

**Year-one scope.** Everything in DESIGN.md sections 1–19 as restated in 00-FREEZE.md: roster of named bots; run loop with policy gate and approvals; engines (HUGO Inference, own keys, local, ACP behind flags); cloud gateway with tunnel, sync, event stream; named companions on Docker, Fly, E2B with full remote control, always-on and failover; browser tools, Teach, skills; MCP host, paste-to-add, OAuth, cloud MCP gateway; plugins and registry; routines with cloud and local schedulers; memory; channels and delegation; Flutter app, web app and portal, extension, CLI; HUGO Inference through Bifrost with Vertex; entitlements; versioning and fleet health; OTel; turnkey installs; demo seed; verification suite.

**Later.** See "Deferred" in 00-FREEZE.md.

**Domain grains.** Account → users/grants; device (host, companion, phone, browser); bot → conversations → messages, runs → tool calls → approvals; channel; routine → triggers → fires/runs; skill → revisions; MCP server → tools; plugin → versions; computer; ledger entry.

**Inputs.** Person messages, files, demonstrations; webhooks, e-mail, app events; MCP tool results; web pages (untrusted). **Outputs.** OUTPUTS.md. **Data lifecycle.** Events are born on the device, synced to the cloud (365 days default), blobs by sha256; secrets never sync as plaintext; deleting an account purges rows and blobs within 30 days; audit is append-only.
