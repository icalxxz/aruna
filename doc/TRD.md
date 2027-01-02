# Technical Requirements Document (TRD) — **Aruna**

**Versi:** 2.0 (Synced with PRD v2.0, BSD v2.0 & `A.1.0.0.0.md`)  
**Tanggal:** 25 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Target Workspace / Repo:** `D:\aruna\GDGoC_BE` (Go + Supabase PostgreSQL + Firebase Auth/Firestore + Resend + Gemini API)

---

## 1. Ringkasan Arsitektur Teknis

- **Backend API & Worker:** Golang berlapis (`cmd/api`, `internal/{config,routes,middleware,models,controllers,services,repositories,ai,utils}`).
- **Identity & RBAC Store:** Firebase Auth + Cloud Firestore (`users`, `companies`, `company_members`, `role_change_requests`, `role_presets`, `code_rotation_logs`).
- **Financial Ledger & Audit DB:** Supabase PostgreSQL (`NUMERIC(18, 2)`, _composite FK_ `(id, company_id)`, RLS aktif, _immutability triggers_, `period_close_checklists`, `ai_trace_rules`, `ai_traces`, `ai_findings`, `executive_snapshots`, `audit_logs`).
- **Email Notification:** Resend (`github.com/resend/resend-go/v4`) domain terverifikasi `arunaid.web.id` dengan `Idempotency-Key`.
- **AI Financial Tracer:** Gemini API _read-only_ terbungkus aturan berversi (`internal/ai/rules/`), `state_hash`, dan `verifier.go`.

---

## 2. Ekstensi Skema Database (Supabase PostgreSQL — Rencana Phase 3)

Tabel inti yang sudah ada (`20261220140001`–`20261220140004`): `companies`, `fiscal_periods`, `accounts`, `journal_entries`, `journal_lines`, `journal_approvals`, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `ai_forecast_runs`, `audit_logs`, `parties`, `dimensions`, `tax_codes`, `fx_rates`, `attachments`, `documents`, `document_lines`, `payments`, `payment_allocations`, `bank_accounts`, `bank_transactions`, `reconciliation_matches`, `fixed_assets`, `depreciation_entries`.

### 2.1 Ekstensi Tenant & Master

- **`companies`:** Tambah kolom:
  - `operating_mode TEXT NOT NULL DEFAULT 'lean' CHECK (operating_mode IN ('lean', 'growth', 'enterprise'))`
  - `active_divisions TEXT[] NOT NULL DEFAULT ARRAY['treasury','ar_billing','ap_procurement','accounting_gl']`
- **Master & Dimensi:** Pastikan `cost_centers` (atau mapping ke `dimensions` dengan `dimension_type='cost_center'`), hierarki `accounts` (`parent_account_id`), dan `parties` (dukung tipe `'customer'|'vendor'|'both'|'employee'|'bank'`) lengkap.

### 2.2 Tracking Tutup Buku (`period_close_checklists`)

```sql
period_close_checklists (
  id UUID,
  company_id UUID,
  period_id UUID,
  division TEXT,
  module_key TEXT,
  status TEXT CHECK (status IN ('PENDING', 'IN_PROGRESS', 'READY', 'VERIFIED', 'BLOCKED')),
  checked_by_uid TEXT,
  verified_by_uid TEXT,
  notes TEXT,
  updated_at TIMESTAMPTZ,
  PRIMARY KEY (id, company_id),
  UNIQUE (company_id, period_id, division, module_key)
)
```

### 2.3 Tabel AI Financial Tracer & Executive Snapshots

- **`ai_trace_rules`**: `id`, `company_id`, `division`, `rules_json` (`JSONB`), `updated_by`, `updated_at`. _Writable_ hanya pada mode `growth`/`enterprise`; _read-only_/default pada `lean`.
- **`ai_traces`**: `id`, `company_id`, `period_id`, `trace_depth` (`'basic'|'standard'|'full'`), `state_hash` (`CHAR(64)`), `status` (`'RUNNING'|'COMPLETED'|'STALE'|'FAILED'`), `summary` (`TEXT`), `created_by`, `created_at`.
- **`ai_findings`**: `id`, `trace_id`, `company_id`, `period_id`, `division`, `category`, `severity` (`'low'|'medium'|'high'|'critical'`), `description`, `suggested_adjustment` (`JSONB`), `status` (`'AI_SUGGESTED'|'APPROVED'|'REJECTED'|'NEEDS_REVISION'|'STALE'`), `reviewed_by`, `review_note`, `reviewed_at`.
- **`executive_snapshots`**: `id`, `company_id`, `period_id`, `state_hash` (`CHAR(64)`), `version` (`INT`), `metrics_json` (`JSONB` berisi 6 payload chart/rasio/DuPont/QoQ/YoY), `approved_by`, `locked_at`. Dilindungi _trigger_ immutability agar snapshot `LOCKED` tidak dapat dimutasi.

### 2.4 Ekstensi `audit_logs`

- Tambah/pastikan kolom: `actor_uid`, `target_uid`, `division`, `old_value` (`JSONB`), `new_value` (`JSONB`), `reason` (`TEXT`), `created_at`.

Seluruh tabel baru wajib memiliki _composite FK_ `(id, company_id)`, indeks `(company_id, period_id)` / `(company_id, status)`, dan kebijakan **Row Level Security (RLS)** terisolasi berdasarkan `company_id`.

---

## 3. Skema Firestore RBAC Hierarkis & Konvensi Penamaan Role

### 3.1 Dokumen `company_members/{company_id}_{firebase_uid}`

```json
{
  "company_id": "uuid",
  "firebase_uid": "string",
  "user_code": "string",
  "email": "string",
  "role": "admin | supervisor | staff | executive",
  "group": "opening_balance | period_audit | final_audit | executive",
  "division": "corpsec_legal | fpa_strategy | treasury | ar_billing | ap_procurement | warehouse_inventory | operations_assets | hr_payroll | tax | accounting_gl | internal_control | internal_audit",
  "role_scope": "owner | main_admin | division_admin | maker | checker | viewer | executive",
  "role_id": "div_admin_audit | preset_cashier_ar | ...",
  "permissions": ["ar_billing:view", "ar_billing:create", "ar_billing:submit"],
  "member_version": 1,
  "status": "pending | active | revoked",
  "broadcast_opted_in": true,
  "joined_at": "timestamp",
  "revoked_at": "timestamp|null"
}
```

### 3.2 Konvensi Penamaan Role (Wajib)

- **SELALU pisahkan** `role_scope` (mis. `division_admin`), `role_id` (mis. `div_admin_audit`), dan `division` (mis. `internal_audit`) untuk menghindari _role explosion_.
- String bertitik seperti `admin.audit` hanya boleh dipakai sebagai **alias tampilan UI atau _preset key_** — **JANGAN PERNAH** dijadikan satu-satunya pemeriksaan otorisasi di middleware Go.

### 3.3 Dokumen `role_change_requests/{request_id}`

```json
{
  "id": "uuid",
  "company_id": "uuid",
  "division": "string",
  "requested_by_uid": "string",
  "target_uid": "string",
  "old_permissions": ["..."],
  "new_permissions": ["..."],
  "old_role_scope": "string",
  "new_role_scope": "string",
  "reason": "string",
  "status": "PENDING_APPROVAL | APPROVED | REJECTED | EXPIRED",
  "expires_at": "timestamp (default +7 days)",
  "reviewed_by_uid": "string|null",
  "review_note": "string|null",
  "created_at": "timestamp",
  "reviewed_at": "timestamp|null"
}
```

---

## 4. Kontrak API Backend (Ekspansi v2.0)

_Endpoint v1.1 (auth, members, codes, journals, cashflow, audits, forecasts, sub-ledger, profile, tasks, notifications) tetap aktif tanpa breaking change._

| Method  | Endpoint                                    | Guard / Otorisasi                                        | Fungsi                                                                                                                                                     |
| :------ | :------------------------------------------ | :------------------------------------------------------- | :--------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `PATCH` | `/api/v1/companies/:id/mode`                | `owner` / main `admin`                                   | Ubah `operating_mode` (`lean`/`growth`/`enterprise`), catat `audit_logs`, berlaku pada periode `OPEN`, auto-seed `ai_trace_rules` saat upgrade dari `lean` |
| `POST`  | `/api/v1/rbac/requests`                     | `division_admin` (own division)                          | Ajukan `role_change_request` dengan diff `old_permissions` vs `new_permissions`, TTL 7 hari, trigger email Resend                                          |
| `GET`   | `/api/v1/rbac/requests`                     | `owner` / main `admin` / `division_admin` (own division) | Daftar antrean dengan diff view & status kedaluwarsa (`EXPIRED`)                                                                                           |
| `POST`  | `/api/v1/rbac/requests/:id/approve`         | `owner` / main `admin`                                   | Setujui permintaan (mendukung batch), update `company_members`, `member_version++`, invalidasi cache RBAC, kirim Resend, catat `audit_logs`                |
| `POST`  | `/api/v1/rbac/requests/:id/reject`          | `owner` / main `admin`                                   | Tolak permintaan, kirim Resend, catat `audit_logs`                                                                                                         |
| `GET`   | `/api/v1/periods/:id/checklists`            | `module:action` sesuai divisi                            | Ambil status _close checklist_ per divisi                                                                                                                  |
| `PATCH` | `/api/v1/periods/:id/checklists`            | `division` terkait / `accounting_gl`                     | Submit/verifikasi _close checklist_ periode `OPEN`                                                                                                         |
| `POST`  | `/api/v1/periods/:id/roll-forward`          | `accounting_gl` / `owner` / `admin`                      | _Roll-forward_ saldo akhir `LOCKED` ke saldo awal periode berikutnya                                                                                       |
| `POST`  | `/api/v1/ai-traces/run`                     | `internal_audit` / `internal_control` / `admin`          | Jalankan AI Financial Tracer _read-only_ dengan `trace_depth` otomatis dari `operating_mode` + `state_hash`                                                |
| `GET`   | `/api/v1/ai-traces/rules`                   | `admin` / `internal_control`                             | Ambil aturan AI aktif (default _read-only_ pada `lean`)                                                                                                    |
| `PUT`   | `/api/v1/ai-traces/rules`                   | `admin` / `internal_control` (non-`lean`)                | Simpan aturan AI kustom. **Wajib ditolak `403` `code: "FEATURE_NOT_AVAILABLE_IN_MODE"` pada `lean`**                                                       |
| `GET`   | `/api/v1/ai-traces/:id/findings`            | `module:action` (`view`)                                 | Daftar temuan AI beserta status & `suggested_adjustment`                                                                                                   |
| `POST`  | `/api/v1/ai-traces/findings/:id/review`     | `internal_audit` / `internal_control` / `admin` (SoD)    | Review temuan (`APPROVED` / `REJECTED` / `NEEDS_REVISION`) + `audit_logs`                                                                                  |
| `GET`   | `/api/v1/executive/dashboard?period_id=...` | `executive` / `owner` / `admin`                          | Payload 6 chart **khusus** dari `executive_snapshots` periode `LOCKED`                                                                                     |

### Kode Error Standar Tambahan

- **`MEMBERSHIP_UPDATED`** (`409 Conflict` / `403 Forbidden`): `member_version` pada request tidak cocok dengan versi aktif di Firestore/cache.
- **`FEATURE_NOT_AVAILABLE_IN_MODE`** (`403 Forbidden`): Percobaan menulis `ai_trace_rules` saat `operating_mode == "lean"`.
- **`STALE_AI_TRACE_BLOCKING_LOCK`** (`409 Conflict`): Percobaan mengunci periode saat masih ada `ai_traces` berstatus `STALE` pada mode `enterprise`.

---

## 5. Rumus Finansial Deterministik & `state_hash`

Seluruh kalkulasi dijalankan di PostgreSQL/Go menggunakan _integer minor unit_ atau _decimal_ (dilarang `float64`):

- **Keseimbangan Neraca:** `Total Assets == Total Liabilities + Total Equity` (toleransi = `0`).
- **Arus Kas Tidak Langsung (_Indirect_):** `Operating Cash Flow = Net Income + Non-Cash Adjustments (Depreciation/Amortization) - ΔOperating Assets + ΔOperating Liabilities`.
- **Margin:**
  - `GPM = (Revenue - COGS) / Revenue`
  - `OPM = EBIT / Revenue`
  - `NPM = Net Income / Revenue`
- **Leverage & Efisiensi:**
  - `DAR = Total Liabilities / Total Assets`
  - `DER = Total Liabilities / Total Equity`
  - `TATO = Revenue / Average Total Assets`
  - `Equity Multiplier = Average Total Assets / Average Total Equity`
- **DuPont Decomposition:**
  - `ROE = NPM × TATO × Equity Multiplier`
- **Delta QoQ / YoY:** `(Current - Previous) / |Previous|` (kembalikan `null` bila penyebut = 0).

### Komputasi `state_hash`

`state_hash = SHA-256(canonical_json(company_id, period_id, sorted_posted_journal_ids_and_totals, sorted_subledger_checksums, period_balances_checksum))`

- Setiap mutasi jurnal atau _sub-ledger_ baru pada periode `OPEN` menghasilkan `state_hash` berbeda sehingga _trace_ aktif dengan hash lama otomatis ditandai **`STALE`**.

---

## 6. Mapping `trace_depth` & Batasan Read-Only Gemini

| `operating_mode` | `trace_depth` | Perilaku `STALE`                           | Aturan Kustom (`ai_trace_rules`)                                   |
| :--------------- | :------------ | :----------------------------------------- | :----------------------------------------------------------------- |
| `lean`           | `basic`       | Peringatan ringan pra-tutup buku           | Dinonaktifkan (`403 FEATURE_NOT_AVAILABLE_IN_MODE`)                |
| `growth`         | `standard`    | Tracking aktif pada _close checklist_      | Dasar dibuka (toleransi rekonsiliasi, _cut-off_, duplikasi)        |
| `enterprise`     | `full`        | Memblokir _lock_ + notifikasi Resend wajib | Penuh per divisi (anomali, reklasifikasi, bobot SoD, _stale lock_) |

### Batasan Tool-Calling Gemini (Read-Only)

- Koneksi/tool yang diekspos ke Gemini hanya diizinkan melakukan pembacaan (_SELECT_ agregasi/snapshot terfilter `company_id` & `period_id`).
- Gemini **tidak memiliki** akses `INSERT`/`UPDATE`/`DELETE` ke tabel buku besar, maupun otoritas mengubah status `posted`/`LOCKED`.
- Output Gemini diwajibkan sesuai JSON Schema dan diverifikasi oleh `verifier.go` sebelum disimpan sebagai `AI_SUGGESTED`.

---

## 7. Hook Notifikasi Resend (`arunaid.web.id`)

| Event                            | Template / Subjek Ringkas                  | `Idempotency-Key`                                            |
| :------------------------------- | :----------------------------------------- | :----------------------------------------------------------- |
| `role_change_request` baru       | Pengajuan perubahan role menunggu approval | `aruna-rbac-req/<company_id>/<request_id>/created`           |
| `role_change_request` diputuskan | Hasil `APPROVED`/`REJECTED`                | `aruna-rbac-req/<company_id>/<request_id>/<status>`          |
| Rotasi kode perusahaan           | Kode akses baru (rutin/manual)             | `aruna-code/<company_id>/<cycle_id>/<recipient_email>`       |
| `ai_traces` menjadi `STALE`      | Peringatan audit AI perlu re-trace         | `aruna-ai-stale/<company_id>/<trace_id>/<state_hash_prefix>` |
