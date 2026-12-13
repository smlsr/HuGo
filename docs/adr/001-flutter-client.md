# ADR-001: Flutter as the Unified Desktop and Mobile Client

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/FRONTEND.md`](../spec/FRONTEND.md), [`docs/spec/SCREENS.md`](../spec/SCREENS.md), [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md)

## Context

HUGO must deliver a consistent native experience across five desktop and mobile operating systems (macOS, Windows, Linux, iOS, and Android) alongside a React web console/portal (`apps/web`) and a Manifest V3 browser extension (`apps/extension`). The client must render streaming chat, interactive approval/MFA cards, live companion computer views (`S07`), local `hugod` IPC/socket parity on desktop, and consistent design tokens across all 45 screens (`S01`–`S45`).

## Decision

Adopt **Flutter** (`apps/hugo_app`, backed by shared Dart packages `packages/hugo_api`, `packages/hugo_ui`, and `packages/hugo_chat`) as the single native client codebase for macOS, Windows, Linux, iOS, and Android, while retaining React/Vite (`apps/web`) for the browser console, org portal, and Platform Admin surfaces (`S23`–`S29`, `S39`–`S43`, `S45`).

Key architectural boundaries:

1. **Generated API contracts only:** Dart DTOs and HTTP clients are generated from `api/openapi/hugo.v1.yaml` via `make gen-dart` (`packages/hugo_api`) and AsyncAPI event envelopes via `make gen-events`. No hand-written request or response DTOs are allowed.
2. **Shared design tokens:** `packages/tokens/tokens.json` feeds both React (`apps/web`) and Flutter (`packages/hugo_ui`) alongside canonical HuGo brand artwork under `assets/brand/`.
3. **Desktop lockstep with `hugod`:** On macOS, Windows, and Linux, the Flutter desktop app communicates with local `hugod` over Unix domain socket / Windows named pipe and coordinates atomic upgrades with `hugod` via `internal/bot/selfupdate` (`lockstep.json`, `F23`).
4. **Identical widget keys and 5 states:** Every clickable on screens `S01`–`S45` binds the canonical test ID / Flutter widget `Key` defined in `docs/spec/SCREENS.md`, renders all five states (`loading`, `empty`, `error`, `ready`, `offline`), and embeds the persistent version footer (`ui-version`) stamped by `apps/hugo_app/tool/buildinfo.dart`.

## Consequences

- **Positive:** One native codebase covers five OS targets with shared streaming chat, live screencast rendering, accessibility semantics, and golden/integration tests (`make app-test`, `make verify AREA=flutter`).
- **Positive:** Desktop users get offline-capable local `hugod` execution with seamless cloud tunnel fallback while mobile users get native push notifications (`ios`/`android`) and deep-link auth (`hugo://auth/callback`).
- **Trade-off:** Two UI toolchains (Flutter/Dart + React/TypeScript) must stay synchronized through shared tokens, OpenAPI/AsyncAPI generators, and `docs/spec/SCREENS.md` test IDs.
