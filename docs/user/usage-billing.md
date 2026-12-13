# Usage Tracking, Cost Receipts & Cloud vs. BYOK/Local Billing (`CR-012`)

HUGO meters every LLM turn, router classification, embedding, companion compute interval, stealth browser session, cloud routine DAG step, and GCS blob operation in-process (`internal/billing/meter`), strictly separating **HuGo Cloud-billed spend** from **BYOK and local execution**.

## Cloud-Billed vs. BYOK / Local Separation

Every row in `usage_ledger` records `hosted_by` (and `credential_source`), guaranteeing transparent billing:

| `hosted_by` | What Ran | Charged to HuGo Cloud Credits? | Shown in Portal (`S23`) & Run Receipt (`S03`) |
| --- | --- | --- | --- |
| **`hugo_cloud`** | Platform-managed HUGO Inference (`cloud:*` via Bifrost), `router_fast`, Fly/E2B cloud companions, platform-backed Browserbase/Kernel sessions, cloud routine DAG steps, GCS blob storage/egress | **Yes** — debits `credit_balances` using integer micro-dollars (`billed_cost_micros`) from versioned `price_list` | Shown under **HuGo Cloud (Billed)** |
| **`byok`** | Customer-owned API keys (local `hugod` BYOK models or tenant BYOK Browserbase/Kernel credentials) | **No (`billed_cost_micros = 0`)** | Shown under **BYOK / Local ($0 Cloud)** alongside optional `estimated_provider_cost_micros` reference estimate |
| **`local`** | Local Ollama/vLLM/MLX/ACP models, local Docker companions, local Playwright/DevTools browsers | **No (`billed_cost_micros = 0`)** | Shown under **BYOK / Local ($0 Cloud)** (`$0`) |

## Granular Token & Call-Kind Breakdown

Every inference and router record captures exact normalized token counts and execution context:

- **Token columns:** `input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, and `total_tokens`.
- **Call kinds (`call_kind`):** `turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, and `subagent` (with `root_run_id` linking subagent spend back to the parent run).
- **Capabilities (`kind`):** `llm`, `router`, `embedding`, `multimodal`, `computer`, `browser`, `routine`, `storage`.

## Inspecting Costs in `S03 Chat` and `S23 Billing and usage`

1. **Per-Run Receipt (`S03 Chat`):** Click `run-usage-receipt` on any reply (backed by `GET /api/v1/runs/{runId}/usage`) to inspect itemized Cloud-billed vs. BYOK/Local tokens, latency, call kinds, and micro-dollar totals for that run and any subagents.
2. **Workspace Usage Dashboard (`S23`, `/portal/billing`):**
   - Switch between **All**, **HuGo Cloud (Billed)**, and **BYOK / Local ($0 Cloud)** using `billing-scope-filter`.
   - Select any date window with `usage-range`.
   - Group totals by **Model / SKU**, **Call Kind**, **Capability**, **Bot**, **Run**, or **Day** using `usage-group-by`.
   - Download the filtered usage ledger in **CSV** or **JSON** with `usage-export`.
3. **Monthly Spend Budgets & Alerts:** Admins (`billing:admin`) set a monthly `hugo_cloud` spend cap, warning threshold percentage (for example Acme's seeded `$500` limit at `80%`), and optional hard-stop (`402 budget_exceeded` on `hugo_cloud` calls; never blocks `byok` or `local` execution) via `budget-save`.
4. **Credits & Invoices:** Top up prepaid credits (`billing-buy`) and open historical invoices (`invoice-open`).

## Nightly Reconciliation

`INFER-CREDITS` nightly reconciliation compares `usage_ledger` totals against Bifrost and cloud provider usage within the `<= 1%` drift tolerance (`Q6`). Operators update future SKU pricing windows on `S29 Operator console` (`sku-price-save`) without rewriting historical ledger records.
