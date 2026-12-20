# Architecture & Feature Document (AFD) — **aruna.org**

**Versi:** 1.1 (Synced with PRD v1.1: Gemini API, Modular AI Rules, 1Q Forecast)  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Tujuan Dokumen
Dokumen ini menyelaraskan **arsitektur sistem** dan **spesifikasi fitur** **aruna.org** dengan PRD v1.1, mencakup pemisahan hibrida antara identitas dan buku besar, folder aturan AI modular (`internal/ai/rules/`), integrasi **Gemini API**, *tuning* operasional di `.env`, serta alur audit dan prediksi **1 kuartal (1Q / 90 hari) ke depan**.

---

## 2. Gambaran Arsitektur (Hybrid Split & Grounded AI)
**aruna.org** memisahkan domain identitas/akses dari buku besar keuangan dan membungkus pemanggilan **Gemini API** dengan kalkulasi deterministik serta verifikasi output:

```text
[Frontend Dashboard (Web)]
   │  Authorization: Bearer <FirebaseIDToken>
   ▼
[Backend Golang API & Worker]
   ├── Firebase Admin SDK ────────────► Verifikasi ID Token & Revocation
   ├── Firestore Repository ──────────► users, companies (rotasi kode), company_members, code_rotation_logs
   ├── Resend Mailer Service ─────────► Broadcast kode rutin (ROUTINE_CODE_ROTATION_DAYS) & manual anti-bocor
   ├── Supabase PostgreSQL (pgx/SQL) ─► Double-entry ledger, AR/AP, rekonsiliasi, aset, period_balances, audit_logs
   └── AI Pipeline (internal/ai/)
         ├── rules/<version>/ ────────► system_rules.md, policies, JSON Schema + manifest.json
         ├── Gemini Client ─────────────► Structured JSON output (timeout, retry, env tuning)
         └── verifier.go ─────────────► Validasi rule_version, data_sha256, allowlist ID & konsistensi angka
```

---

## 3. Komponen Arsitektur & Batas Tanggung Jawab

| Komponen | Teknologi / Lokasi | Tanggung Jawab Utama | Batasan / Larangan |
| :--- | :--- | :--- | :--- |
| **API & Scheduler** | Golang (Go) | Validasi token, RBAC/scope, *dual-approval* atomik, simulasi 1Q deterministik, *cron* rotasi, *trigger* rotasi manual | Jangan hitung nominal uang dengan `float64` |
| **Identitas & Keanggotaan** | Firebase Auth + Firestore | Google Sign-In, profil, `user_code`, `company_members`, *hash* kode rutin & manual | Bukan sumber kebenaran saldo/jurnal |
| **Ledger & Audit DB** | Supabase PostgreSQL | `NUMERIC(18, 2)`, *composite FK*, *trigger* lock/immutability, `period_balances`, `ai_audit_*`, `ai_forecast_runs`, `audit_logs` | Jangan buat relasi FK langsung ke Firestore |
| **Email Broadcast** | Resend (`resend-go/v4`) | Kirim notifikasi kode satu per satu dengan `Idempotency-Key` | Jangan pakai `onboarding@resend.dev` di produksi |
| **AI Rules & Verifier** | `internal/ai/rules/` + `verifier.go` | Menyimpan aturan berversi, skema JSON, *check* `data_sha256` & *allowlist* ID | Dilarang menyimpan output gagal verifikasi |
| **AI Auditor & Forecaster** | Gemini API (`GEMINI_API_KEY`) | Narasi audit, koreksi draf, anomali, *checklist*, & skenario 1Q (*conservative*, *base*, *optimistic*) | Dilarang menghitung saldo akhir atau mengarang data |

---

## 4. Katalog Fitur & Alur Kerja

### F-01: Autentikasi & Resolusi Konteks Pengguna
* FE mengirim Firebase ID Token ke *middleware* Golang.
* Golang memverifikasi token dan me-resolve `company_id`, `user_code`, `role`, `scopes`, serta `status` (`pending` | `active` | `revoked`).
* *Cache* keanggotaan memakai TTL dari `MEMBER_CACHE_TTL_SECONDS` dan di-*invalidate* saat Admin mengubah status user.

### F-02: Onboarding, Persetujuan & Pencabutan Karyawan
* User baru masuk ke antrean `pending` setelah Google Sign-In.
* Admin menyetujui, menetapkan `role` (`admin` | `supervisor` | `staff`) dan `scopes` (`sales`, `procurement`, `treasury`, `assets`), lalu mendaftarkan email ke daftar siaran.
* Saat Admin menonaktifkan/menghapus karyawan, akses API langsung ditolak (`403`) dan email dikeluarkan dari siaran.

### F-03: Rotasi Kode Perusahaan & Broadcast Resend
* **Jalur Rutin (`ROUTINE_CODE_ROTATION_DAYS`, default 7 hari):** *Scheduler* membuat `cycle_id` & kode baru, mengirim email ke **Admin + seluruh karyawan `active`**, dan mewajibkan **seluruh pengguna termasuk Admin** login/verifikasi ulang.
* **Jalur Manual (Anti-Bocor):** Dipicu Admin via endpoint rotasi manual; membuat `cycle_id` & kode baru, menyiarkan ke penerima aktif, **Admin tidak perlu login ulang**, sedangkan **seluruh karyawan** wajib login/verifikasi ulang.

### F-04: Buku Besar, Sub-Ledger & Rekonsiliasi
* Mendukung `journal_entries`, `journal_lines`, `documents` (AR/AP), `payments`, `payment_allocations`, `bank_transactions`, `reconciliation_matches`, serta `fixed_assets` & `depreciation_entries`.
* Seluruh relasi lintas tabel finansial memakai *composite foreign key* `(id, company_id)` untuk mencegah kebocoran *tenant*.

### F-05: Dual-Approval & Immutability Jurnal
* Alur status: `draft` -> `pending_review` -> `posted` / `rejected` -> `reversed`.
* Posting hanya sah jika **Admin** dan **Supervisor** keduanya `approved` dalam transaksi DB serta `fiscal_periods.status <> 'locked'`.
* Hak veto Supervisor menolak jurnal beserta `rejection_reason`; koreksi jurnal `posted` wajib memakai *reversal entry*.

### F-06: Audit AI, Analisis Anomali & Prediksi 1Q (Anti-Halusinasi)
* **Agregasi & Simulasi Deterministik:** SQL/Go menghitung *cashflow* kuartalan, anomali kandidat, serta proyeksi 1Q (`FORECAST_HORIZON_DAYS`, default 90 hari) untuk skenario *conservative*, *base*, dan *optimistic*.
* **Hashing & Aturan Modular:** Backend menghasilkan `data_sha256` dan memuat aturan aktif dari `internal/ai/rules/<AI_RULES_VERSION>/`.
* **Gemini + Verifier:** Pemanggilan Gemini memakai *structured JSON output*, `AI_TIMEOUT_SECONDS`, dan `AI_MAX_RETRIES`, lalu divalidasi oleh `verifier.go` sebelum disimpan ke `ai_audit_runs` & `ai_audit_findings` (audit) atau `ai_forecast_runs` (proyeksi 1Q).
* **Endpoint Terkait:** `/api/v1/audits/run`, `/api/v1/audits/runs`, `/api/v1/audits/runs/{run_id}`, `/api/v1/audits/findings`, `/api/v1/audits/findings/{finding_id}`, `/api/v1/ai/chat`, `/api/v1/ai/status`, `/api/v1/forecasts/1q`, dan `/api/v1/forecasts/{id}`.

---

## 5. Struktur Folder Backend (Go) & Aturan AI
* `cmd/api/main.go` — *bootstrap* konfigurasi, koneksi DB/Firestore, *scheduler*, dan server HTTP.
* `internal/config/` — `env.go` (validasi *tuning* & *env* saat *startup*), `database.go`, `firebase.go`, `firestore.go`.
* `internal/middleware/` — `auth.go`, `rbac.go`, `cors.go`, `logger.go`.
* `internal/routes/` — pengelompokan endpoint `/api/v1`.
* `internal/models/` — struct request/response, *member*, *journal*, *cashflow*, *forecast*, *audit*.
* `internal/controllers/` — validasi HTTP & pemetaan JSON.
* `internal/services/` — *member*, *code_rotation*, *email* (Resend), *journal*, *cashflow*, *forecast*, *audit*.
* `internal/repositories/` — *query* Firestore & Supabase PostgreSQL.
* `internal/ai/` — `client.go` (Gemini API), `loader.go`, `verifier.go`, serta folder `rules/` (`manifest.json` dan `<version>/` berisi `system_rules.md`, `audit_policy.json`, `forecast_policy.json`, `response_schema.json`).
* `internal/utils/` — `money.go`, `hash.go`, `validator.go`.
* `supabase/migrations/` — migrasi DDL PostgreSQL (termasuk `ai_forecast_runs` & sub-ledger) & kebijakan RLS Supabase.

---

## 6. Keputusan Desain & Mitigasi Risiko
* **Drift status Firestore vs API:** Mitigasi dengan *lookup* server-side, TTL `MEMBER_CACHE_TTL_SECONDS`, dan *invalidation* eksplisit saat `revoke`/`delete`.
* **Duplikasi broadcast email:** Mitigasi dengan `Idempotency-Key` berbasis `company_id`, `cycle_id`, dan email penerima.
* **Manipulasi pasca-posting:** Mitigasi dengan *trigger* `fn_guard_journal_period`, `fn_guard_posted_journal_mutation`, `fn_guard_posted_journal_lines`, dan `trg_check_journal_balanced`.
* **Halusinasi atau *drift* angka AI:** Mitigasi dengan kalkulasi deterministik di SQL/Go, *schema* JSON Gemini, aturan berversi di `internal/ai/rules/`, dan validasi `data_sha256` + *allowlist* ID di `verifier.go`.