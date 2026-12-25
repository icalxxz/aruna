# TASK: Enterprise Expansion of aruna.org Backend (Docs -> DB -> Go Implementation -> Verified Run)

You are working inside the `aruna.org` backend repository (`D:\GDGoC_BE`), built with **Go**, **Supabase PostgreSQL** (RLS, double-entry triggers, sub-ledger, fiscal period locks), **Firebase Auth & Firestore** (`company_members`, hierarchical RBAC, rotating company codes), **Resend** (`arunaid.web.id`), and **Gemini API**.

## Objective
Expand the backend architecture, documentation, database schema, RBAC, and APIs from a basic financial backend into a **scalable, quarterly SaaS financial & auditing system** serving **UMKM (`lean`) -> Growth (`growth`) -> Enterprise (`enterprise`)**, aligned with accrual accounting principles (`Assets = Liabilities + Equity`, Income Statement, Balance Sheet, Cash Flow, Ratios, DuPont, QoQ/YoY).

**Scope Note (Deferred):** Do NOT implement billing, subscriptions, plans, or QRIS/payment gateway integrations yet. However, keep `operating_mode` cleanly structured so future `plans`/`subscriptions` tables can attach without refactoring the ledger or RBAC.

Do NOT break existing working modules, double-entry constraints, or tenant isolation (RLS). Work strictly step-by-step and update `progress.md` at the end of each phase.

---

## Core Architectural Decisions (Source of Truth)

### 1. Three Main Operational Groups (UI & Workflow Mapping)
1. **Kelompok 1 — Saldo Awal (`opening_balance`)**
   - Supports *roll-forward* from the previous locked period snapshot plus detailed initial *sub-ledgers* (Cash/Bank & in-transit, AR/AP open invoices, Inventory per SKU/warehouse, Fixed Assets + useful life & accumulated depreciation, Accrued Payroll, Tax, Equity/Capital).
2. **Kelompok 2 — Audit Transaksi per Periode (`period_audit`)**
   - Operational *sub-ledgers* separated from manual journals: AR (Order-to-Cash), AP (Procure-to-Pay), Inventory/Costing, Treasury/Bank Recon, Payroll/Accruals/Depreciation, Tax adjustments.
   - Maker -> Checker -> Dual Approval (`admin` + `supervisor` / `internal_control`) before posting to the general ledger (enforced based on active `operating_mode` for `OPEN` periods).
3. **Kelompok 3 — Audit Hasil Akhir (`final_audit`)**
   - Per-division close checklist, Income Statement, Balance Sheet, Cash Flow (direct/indirect), Equity Changes, Ratios (Liquidity, Leverage, Activity, Profitability, DuPont), QoQ/YoY comparisons, AI Trace findings, Audit Trail, and Final Period Lock.

### 2. Tenant Operating Modes & Onboarding (`lean` | `growth` | `enterprise`)
Single unified DB & RBAC schema; UI complexity and workflow strictness scale by tenant configuration (no legal-document verification required at signup):
- **`lean` (UMKM)**: Core modules active (Cash/Bank, Sales/AR, Purchases/AP, Basic GL), simplified owner approval, lightweight UI, pre-seeded **Role Preset Templates** (e.g., Cashier/AR, Purchasing/AP, Bookkeeper, Viewer) so owners do not configure permissions from scratch.
- **`growth` (Medium)**: Separated sub-ledgers + **delegated division role change requests** (`PENDING_APPROVAL` -> Owner/Admin approval).
- **`enterprise` (Large)**: All 12 active divisions, strict Maker -> Checker -> Dual Approval (`admin` + `internal_control`), full AI Financial Tracer, and Executive Dashboard (`LOCKED` snapshots only).

**Onboarding & Mode Switching Rules:**
- Triggered right after company creation (immediately after `company_id` and rotating company code are generated; keep the code visible/copyable).
- Includes a safe **"Lewati / Skip"** button that defaults `operating_mode` to `lean`.
- Switchable anytime via Company Settings (`PATCH /api/v1/companies/:id/mode`, restricted to `owner`/`admin`).
- **Soft-Switch (Forward-Looking Rules)**: Switching modes applies stricter controls (`dual approval`, 12-division close checklists) **only to `OPEN` periods**. Already `LOCKED` periods remain immutable, and downgrading mode hides non-core divisions in UI without deleting historical data.

### 3. SaaS Division Structure & Hierarchical Delegated RBAC (No Internal Tenant IT)
Model **12 active divisions** inside each tenant using hierarchical RBAC in Firestore (`group`, `division`, `role_scope`, `role_id`, `permissions` array using `module:action` flags like `view`, `create`, `submit`, `approve`, `lock`, avoiding role explosion):
1. `corpsec_legal` (Corporate Secretary & Legal — Equity, IP, contracts, CALK)
2. `fpa_strategy` (FP&A / Strategy — Quarterly targets, cost center budgets, variance, 1Q forecast)
3. `treasury` (Treasury & Cash Management — Cash/bank, loans, FX, bank recon)
4. `ar_billing` (Sales, Billing & AR — Open invoices, sales, returns, deferred revenue)
5. `ap_procurement` (Procurement & AP — PO, goods receipt, vendor bills, payments)
6. `warehouse_inventory` (Warehouse & Supply Chain — Stock opname, mutations, COGS adjustments)
7. `operations_assets` (Operations & Asset Management — Fixed assets, depreciation runs)
8. `hr_payroll` (HR & Payroll — Accrued salaries, benefits, cost center allocation)
9. `tax` (Tax — Prepaid tax, tax payable, deferred tax, fiscal recon)
10. `accounting_gl` (Accounting / General Ledger — CoA, consolidation, balance check, draft close)
11. `internal_control` (Internal Control & Risk — SoD check, anomaly validation, dual approval)
12. `internal_audit` (Internal Audit / Final Audit — Read-only full audit, AI finding review, lock recommendation)

**Authority Hierarchy:**
- **Level 1 — `owner` / Main `admin`**: Full control over role templates, `operating_mode`, company code rotation, and final approval (`APPROVED`/`REJECTED`) of delegated role change requests.
- **Level 2 — `division_admin` (Admin Divisi)**: Can draft and submit role/permission change requests (`role_change_requests` with status `PENDING_APPROVAL`) **only for members within their own division**. Changes do NOT take effect until approved by `owner`/main `admin`.
- **Level 3 — Staff / Maker / Checker / Viewer**: Executes daily operations scoped by `group`, `division`, and `module:action`.
- **Role Naming Convention**: Always separate `role_scope` (e.g., `division_admin`), `role_id` (e.g., `div_admin_audit`), and `division` (e.g., `internal_audit`) instead of hardcoding dotted role strings to avoid role explosion. If `admin.<division>` (e.g., `admin.audit`) is used, treat it strictly as a UI display alias or preset key—NEVER as the sole authorization check in Go middleware.

**External / Special Actors:**
- `executive` (Executive / Board): Read-only consumer of **approved & locked** final snapshots and strategic sign-off; NOT a daily maker/operator.
- **Platform Support / IT Call Center**: Handled externally by `aruna.org` support (NOT a tenant IT role).

**Mandatory RBAC Guardrails & Workflows:**
1. **SoD & Permission Ceiling**: Block self-approval (same user cannot be both maker and dual approver on the same journal or AI finding). Division admins cannot propose cross-division access or sensitive permissions like `periods:lock` or altering `internal_audit`.
2. **Diff View & Expiry Queue**: `role_change_requests` store `old_permissions` vs `new_permissions` diff, support batch approve/reject, and enforce an automatic TTL (`expires_at`, default 7 days).
3. **Session / Context Invalidation on Member Transfer or Role Change**:
   - When a role/division change or transfer is `APPROVED`, update `company_members`, increment `member_version` (session epoch), and immediately invalidate the Go RBAC cache.
   - Any subsequent API request carrying an outdated `member_version` MUST be rejected (`409 Conflict` / `403 Forbidden` with `code: "MEMBERSHIP_UPDATED"`), forcing the client to reset its active workspace and re-enter with the updated role context (requiring the **active rotating company code** when joining/re-verifying across companies or when company policy enforces code re-verification).
4. **Automated Email Notifications (Resend `arunaid.web.id`)**: Send deduplicated/rate-limited emails (never leaking secrets) for:
   - New `role_change_request` awaiting owner/admin approval
   - Request `APPROVED` or `REJECTED` outcome
   - Manual/scheduled company code rotation
   - Active `ai_traces` / `ai_findings` invalidated to `STALE`
   - **Gemini API key quota/error alerts routed by `operating_mode`**:
     - `lean` (platform-managed key): notify **aruna.org platform developers** (`PLATFORM_DEV_ALERT_EMAIL`)
     - `growth` & `enterprise` (tenant BYOK key): notify the **tenant `owner`/main `admin`** (never the platform dev team)
5. **Audit Trail**: Append-only `audit_logs` records for every `operating_mode` switch and role/division change (`actor_uid`, `target_uid`, `division`, `old_value`, `new_value`, `reason`, `timestamp`).

### 4. Gemini AI Financial Tracer (Human-in-the-Loop, No Silent Mutation)
- **Role**: Traces data end-to-end (`opening_balance` -> `sub-ledger` -> `journal_entries` -> `period_balances`), detects anomalies/duplicates/cut-off errors, and proposes adjustments/reclassifications.
- **Hard Guardrail**: Gemini NEVER writes directly to final ledger balances or executes arithmetic truth. All AI outputs are stored as `AI_SUGGESTED` findings bound to `period_id` and a deterministic `state_hash` of the current snapshot.
- **API Key Management & Audit Cadence (`key_source`)**:
  - **`lean` (UMKM)**: Uses the **default server-managed `GEMINI_API_KEY`** (tenants CANNOT supply/edit API keys). Audits are limited to **at most 1 run per 7 days** (7-day cooldown enforced server-side). If the platform key hits quota/error (`401`/`403`/`429`), mark the trace `FAILED` and send a deduplicated Resend alert to **platform developers** (`PLATFORM_DEV_ALERT_EMAIL`).
  - **`growth` (Medium) & `enterprise` (Large)**: **BYOK (Bring Your Own Key)** — tenants supply their own Gemini API key, stored encrypted at rest (AES-GCM) in the backend DB (never returned plaintext to the client or stored in browser local storage). On-demand / pre-lock runs permitted per tenant key quota. If the tenant key is invalid or exhausted (`AI_KEY_INVALID` / `AI_QUOTA_EXCEEDED`), mark the trace `FAILED` and send a deduplicated Resend alert to the **tenant `owner`/main `admin`**.
- **Mode-Aware Depth (`trace_depth`)**: Reuse a **single AI Tracer service**, but scale trace depth, calculation scope, `STALE` strictness, output tone, and **custom rules availability** automatically based on `operating_mode`:
  - **`basic` (`lean` / UMKM)**: Core cash/bank, daily transactions, and simple opening balance. Checks duplicate receipts/transactions, basic expense/cash miscategorizations, minor variances, and rough cash runway/buffer. Light `STALE` warnings before close; practical, owner-friendly summary language. **Custom AI rules/calculation configuration is DISABLED** (fixed default basic checks only; no UI or API access to configure AI thresholds/rules).
  - **`standard` (`growth` / Medium)**: Adds AR/AP sub-ledgers, basic inventory, and bank reconciliation. Checks month-end cut-off errors, duplicate invoices, unusual stock mutations, category margins, and basic QoQ trends. Active `STALE` tracking on period close; operational summary + correction checklist. **Basic custom AI rules UNLOCKED** (e.g., reconciliation tolerance, cut-off day thresholds, duplicate invoice rules).
  - **`full` (`enterprise` / Large)**: End-to-end across all 12 divisions, fixed assets, accruals, tax, and cost centers. Checks cross-division anomalies, complex reclassifications, and SoD risks; computes full DuPont, ratios, cash waterfall, and 1Q forecast. Strict `state_hash` verification, lock-blocking `STALE` invalidation + Resend alerts; structured audit findings per division & severity. **Full custom AI rules UNLOCKED** (per-division anomaly thresholds, reclassification rules, SoD risk weights, and stale lock policies).
  - *Invariants across all modes*: Read-only AI access, deterministic Go/SQL math, and human approval (`AI_SUGGESTED` -> `APPROVED`) remain strictly enforced.
  - *Mode Upgrade Default*: When switching from `lean` to `growth` or `enterprise`, automatically seed a safe default ruleset and prompt the admin to configure their BYOK Gemini API key.
- **Stale Protection**: If any new journal or sub-ledger mutation occurs after a trace run, mark active traces/findings as `STALE` (with severity/lock-blocking governed by `trace_depth`), trigger a Resend notification (mandatory in `enterprise`), and require a re-trace before period lock.
- **Approval -> Executive Dashboard**: Only after human approval (`APPROVED`) and deterministic PostgreSQL double-entry execution + period lock (`LOCKED`) does the snapshot feed **Executive Dashboard charts**:
  1. Waterfall: Net Income -> Working Capital Deltas -> Operating Cash Flow -> Ending Cash
  2. Stacked Bar & Margin Trend (QoQ/YoY): Revenue, COGS, OPEX, EBIT, GPM, OPM, NPM
  3. Balance Sheet Composition & Leverage (DAR, DER, Equity Multiplier)
  4. DuPont Decomposition Tree (ROE = NPM * TATO * Equity Multiplier)
  5. AI Trace & Anomaly Heatmap (findings per division, severity, approval rate, audit trail)
  6. Cash Runway & 1Q Forecast Band (low/base/high vs actuals)

---

## Execution Plan (Follow Strictly in Order)

### Phase 1: Repository Audit
- Inspect the current folder layout (`cmd`, `internal`, `routes`, `controllers`, `services`, `models`, SQL migrations, `.env.example`), existing AI rules folder, and `PRD.md`, `TRD.md`, `BSD.md`, `AFD.md`, `AGENTS.md`, `progress.md`.
- Summarize what already exists vs. what needs to be added or refactored before editing files.

### Phase 2: Documentation Updates
Update the documentation to match the architecture above (keeping existing conventions):
- `PRD.md`: Scope of the 3 groups, `operating_mode` (`lean`/`growth`/`enterprise`) onboarding + skip + settings switch, 12 SaaS divisions, delegated role request workflow, Resend notifications (including mode-routed AI quota alerts), Executive view, Platform Support escalation, mode-aware AI Financial Tracer (`trace_depth`, 7-day `lean` cooldown, BYOK for `growth`/`enterprise`, custom rules gating), and Executive chart specifications.
- `BSD.md`: Business rules for opening balance roll-forward, quarterly flow vs stock rules (QoQ/YoY), soft-switch rules (`OPEN` vs `LOCKED`), maker-checker-approver & SoD separation, permission ceiling, `role_change_requests` TTL/expiry, `member_version` session invalidation, AI `AI_SUGGESTED -> APPROVED -> LOCKED` lifecycle, custom AI rules gating, 7-day `lean` audit cooldown, BYOK key handling, and mode-aware `STALE` invalidation.
- `TRD.md`: Updated PostgreSQL schema, Firestore RBAC schema (`company_members` with `group`, `division`, `role_scope`, `role_id`, `permissions`, and `member_version`; `role_change_requests`; preset templates), role naming convention rules, API endpoint contracts (mode switch, RBAC approval queue, mode-gated AI rules, BYOK encrypted key endpoints), deterministic financial calculation formulas, `state_hash` computation, `trace_depth` mapping, Resend trigger hooks (with deduplication & routing to dev vs tenant admin), and Gemini tool-calling read-only constraints.
- `AFD.md`: Architecture flow diagrams (Mermaid) for Company Creation + Operating Mode Onboarding, Delegated Role Change Request -> ACC -> Session Invalidation, Opening Balance Lock, Period Transaction Dual Approval, AI Tracer Loop (including 7-day cooldown & BYOK quota alert routing), and Executive Snapshot publishing.
- Update AI rules / `AGENTS.md` if needed to enforce these invariants.

### Phase 3: Database Migrations (Supabase PostgreSQL)
Create clean, idempotent SQL migration files (respecting RLS & tenant isolation via `company_id`):
1. Master & Dimension extensions (if missing): `cost_centers`, hierarchical `chart_of_accounts`, `parties` (customer/vendor/bank/employee).
2. Tenant configuration extension: `operating_mode` (`lean` | `growth` | `enterprise`), `active_divisions` (if stored in Postgres alongside Firestore sync), and encrypted BYOK `gemini_api_key_enc` (or dedicated `tenant_ai_configs` table with `company_id`, `key_source` [`platform`|`byok`], `gemini_api_key_enc`, `last_trace_at`, `updated_at`).
3. Opening balance & close tracking: `period_close_checklists` (status per division/module per `period_id`).
4. AI Tracer & Executive tables:
   - `ai_trace_rules` (`id`, `company_id`, `division`, `rules_json` JSONB, `updated_by`, `updated_at` — writable only in `growth`/`enterprise`, read-only/defaulted in `lean`)
   - `ai_traces` (`id`, `company_id`, `period_id`, `trace_depth` [`basic`|`standard`|`full`], `key_source` [`platform`|`byok`], `state_hash`, `status` [`RUNNING`|`COMPLETED`|`STALE`|`FAILED`], `error_code`, `summary`, `created_by`, `created_at`)
   - `ai_findings` (`id`, `trace_id`, `company_id`, `period_id`, `division`, `category`, `severity`, `description`, `suggested_adjustment` JSONB, `status` [`AI_SUGGESTED`|`APPROVED`|`REJECTED`|`NEEDS_REVISION`|`STALE`], `reviewed_by`, `review_note`, `reviewed_at`)
   - `executive_snapshots` (`id`, `company_id`, `period_id`, `state_hash`, `version`, `metrics_json` JSONB for charts/ratios/DuPont/QoQ/YoY, `approved_by`, `locked_at`)
5. Ensure `audit_logs` supports role/mode change events (`old_value` / `new_value` JSONB, `actor_uid`, `target_uid`, `division`, `reason`).
6. Enforce appropriate indexes, foreign keys, RLS policies, and immutability checks on locked snapshots.

### Phase 4: Backend Implementation (Go, Modular Layers)
Follow the repository's existing layered structure (`models`, `services`, `controllers`, `routes`, `middleware`):
1. **Operating Mode & Preset Templates**:
   - Endpoint `PATCH /api/v1/companies/:id/mode` (`owner`/`admin` only) with `audit_logs` entry, forward-looking `OPEN`-period enforcement, and automatic default AI ruleset seeding + BYOK prompt flag when upgrading from `lean` to `growth`/`enterprise`.
   - Default `lean` preset seeding on company creation (ready-to-use UMKM role templates).
2. **RBAC, Delegated Approval Queue & Session Invalidation**:
   - Extend Firestore `company_members` parsing (`group`, `division`, `role_scope`, `role_id`, `permissions`, `member_version`) and Go middleware to enforce `module:action` checks (never relying solely on dotted role strings like `admin.audit`), `executive` read-only access, SoD/permission ceiling, and `member_version` mismatch rejection (`409`/`403` `MEMBERSHIP_UPDATED`).
   - Endpoints for `role_change_requests`: submit (`POST /api/v1/rbac/requests` by `division_admin`), list with diff view & expiry check (`GET /api/v1/rbac/requests`), and approve/reject/batch (`POST /api/v1/rbac/requests/:id/approve` & `/reject` by `owner`/main `admin`) with RBAC cache invalidation + `audit_logs`.
3. **Resend Notification Hooks (`arunaid.web.id`)**:
   - Wire deduplicated/rate-limited email notifications for role request creation/approval/rejection, company code rotation, AI `STALE` invalidation, and Gemini API quota/error alerts routed to `PLATFORM_DEV_ALERT_EMAIL` (`lean`) vs tenant `owner`/`admin` (`growth`/`enterprise`).
4. **Deterministic Financial Engine**: Implement/extend precision-safe (integer/decimal, never float64 for accounting truth) Go calculations for Income Statement, Balance Sheet balance check, indirect Cash Flow reconciliation, Liquidity/Leverage/Activity/Profitability ratios, DuPont decomposition, and QoQ/YoY deltas.
5. **Period Close Checklist & Roll-Forward**: Endpoints to submit/verify division checklists (scoped by `operating_mode` & `active_divisions`) and roll forward locked ending balances to the next period's opening balances.
6. **AI Financial Tracer Service**:
   - Endpoint to trigger a trace (`POST /api/v1/ai-traces/run`) using read-only PostgreSQL data, resolving `trace_depth` (`basic` | `standard` | `full`) and `key_source` (`platform` | `byok`) from `operating_mode` + `state_hash`.
   - Enforce **7-day cooldown** for `lean` (`429 Too Many Requests`, `code: "AUDIT_COOLDOWN_ACTIVE"`, returning `next_eligible_at`).
   - Encrypted BYOK key endpoint (`PUT /api/v1/ai-traces/api-key`, AES-GCM at rest): reject in `lean` (`403`, `code: "FEATURE_NOT_AVAILABLE_IN_MODE"`), enabled in `growth`/`enterprise` (`owner`/`admin` only).
   - Map Gemini `401`/`403`/`429` errors to `FAILED` trace status (`AI_KEY_INVALID` / `AI_QUOTA_EXCEEDED`) and trigger mode-routed Resend alerts without leaking key material.
   - Mode-gated custom AI rules endpoints (`GET`/`PUT /api/v1/ai-traces/rules`): reject with `403` / `code: "FEATURE_NOT_AVAILABLE_IN_MODE"` when `operating_mode == "lean"`, allow basic rules in `growth`, and full per-division rules in `enterprise`.
   - Automatic `STALE` invalidation hook when new journals/sub-ledger entries are posted in the same open period (enforcing lock-blocking + Resend notification per `trace_depth`).
   - Endpoints to list findings, review (`approve` / `reject` / `needs_revision`) with dual-control validation and `audit_logs` recording.
7. **Executive Snapshot API**:
   - Publish locked snapshot on final period lock.
   - Read-only endpoint (`GET /api/v1/executive/dashboard?period_id=...`) returning the 6 structured chart payloads **only** from `LOCKED` snapshots.

### Phase 5: Verification & Run
- Run `go build ./...` and `go vet ./...` and fix any compilation/type errors.
- Write and run unit tests (`go test ./...`) covering:
  - Balance check & Cash Flow reconciliation
  - DuPont & Ratio calculations
  - `state_hash` change marking `ai_traces`/`ai_findings` as `STALE` (and `trace_depth` resolution across `lean`/`growth`/`enterprise`)
  - `lean` 7-day audit cooldown returning `AUDIT_COOLDOWN_ACTIVE`
  - BYOK key endpoint gating (`lean` rejected; `growth`/`enterprise` encrypted storage) and quota/error alert routing (`lean` -> platform dev; `growth`/`enterprise` -> tenant admin)
  - Custom AI rules gating (`lean` rejected with `FEATURE_NOT_AVAILABLE_IN_MODE`; `growth`/`enterprise` allowed)
  - RBAC denial (e.g., `executive` cannot write journals; `ar_billing` cannot lock period; `division_admin` cannot self-approve or escalate beyond ceiling)
  - `member_version` mismatch returning `MEMBERSHIP_UPDATED` after approved transfer/role change
  - `operating_mode` switch (`lean` -> `enterprise`) preserving `LOCKED` periods
- Verify the server starts cleanly with `.env` validation (without exposing secrets, including `PLATFORM_DEV_ALERT_EMAIL` and encryption key for BYOK).
- Update `progress.md` with exact files changed, new endpoints, migration instructions for Supabase SQL Editor, and any remaining follow-ups.

Start now with **Phase 1: Repository Audit** and present your findings concisely before making large code edits.