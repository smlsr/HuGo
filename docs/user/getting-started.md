# Getting Started with HUGO

This walkthrough takes you from a fresh local stack to chatting with the seeded `atlas` bot, reviewing an approval card, and pairing the `hugo` CLI.

## 1. Launch and Seed the Local Stack

Start all local HUGO services behind Caddy (`https://hugo.localtest.me`), load deterministic demo seed data, and verify readiness:

```bash
make up
make seed
make ready
```

## 2. Sign In as the Default Seed Persona

1. Open `https://hugo.localtest.me/login` (`S01 Sign in`).
2. Click **Sign in with SSO** (`login-sso`) or **Continue with Google** (`login-google`) against the local fake IdP.
3. Choose the default seeded persona:
   - **Organization:** `acme` (Acme Robotics, `pro` plan)
   - **User:** `owner@acme.test` (other roles available for testing: `admin@acme.test`, `member@acme.test`, `approver@acme.test`, `viewer@acme.test`; cross-tenant isolation workspace: `owner@globex.test` on `globex`)
4. You land on `S02 Roster` (`/`) showing Acme's seeded bots (`atlas`, `scout`, `ledger`, `relay`) and the `ops` channel.

## 3. Chat with `atlas` and Inspect Cost Receipts

1. Click `atlas` (`roster-row`) to open `S03 Chat`.
2. Pick a model via `model-selector-pill` (for example `CLOUD`, `Adaptive NEON`, or a permitted `cloud:` / `local:` model) and send a prompt (`composer-send`).
3. Expand any tool step (`activity-row`) to inspect tool inputs/outputs and click `run-usage-receipt` to view the itemized Cloud-billed vs. BYOK/Local token and cost receipt (`CR-012`).

## 4. Answer Open Approval Cards

Acme is seeded with open `send` and `pay` approval cards. Open `S10 Approvals inbox` (`/approvals`) or view the inline card (`S04`):

- Click `approval-allow-once` to allow one execution, `approval-allow-conversation` for the current chat, `approval-allow-always` to persist a policy rule, or `approval-deny` to block the side effect.

## 5. Use the `hugo` CLI

Authenticate against your local stack or local `hugod` socket and run common commands:

```bash
hugo --cloud https://hugo.localtest.me version
hugo --cloud https://hugo.localtest.me login
hugo --cloud https://hugo.localtest.me bots list
hugo --cloud https://hugo.localtest.me chat atlas "Summarize today's morning brief."
```

To link your workstation as a local `hugod` host device and manage the local cache:

```bash
hugo --cloud https://hugo.localtest.me link --kind host
hugo service install
hugo service status
hugo cache status
```

See the [User Guide Index](README.md) for every screen (`S01`–`S45`).
