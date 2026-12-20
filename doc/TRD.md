# Technical Requirements Document (TRD) — **aruna.org**

**Versi:** 1.1 (Synced with PRD v1.1, AFD v1.1 & BSD v1.1: Gemini API, Modular AI Rules, 1Q Forecast)  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Target Workspace / Repo:** Backend Golang + Supabase PostgreSQL + Firebase Auth/Firestore + Resend + Gemini API  

---

## 1. Ringkasan Arsitektur Teknis
**aruna.org** memakai arsitektur hibrida yang memisahkan identitas/keanggotaan dari buku besar keuangan serta membungkus integrasi **Gemini API** dengan kalkulasi deterministik dan verifikasi *output*:
* **Backend API & Worker:** Golang (Go), struktur modular berlapis (`cmd/api`, `internal/config`, `internal/routes`, `internal/middleware`, `internal/models`, `internal/controllers`, `internal/services`, `internal/repositories`, `internal/ai`, `internal/utils`, `supabase/migrations/`).
* **Identity & Membership:** Firebase Authentication (Google Sign-In) + Cloud Firestore (`users`, `companies`, `company_members`, `code_rotation_logs`).
* **Ledger & Audit DB:** Supabase PostgreSQL sebagai *single source of truth* keuangan (`NUMERIC(18, 2)`, *composite FK*, *trigger*, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `ai_forecast_runs`, `audit_logs`).
* **Email Broadcast:** Resend (`github.com/resend/resend-go/v4`) dengan header `Idempotency-Key`.
* **AI Auditor & 1Q Forecaster:** Gemini API (`GEMINI_API_KEY`) dengan aturan berversi di `internal/ai/rules/`, *structured JSON output*, serta verifikasi `verifier.go` di atas agregasi/simulasi deterministik SQL/Go.

---

## 2. Struktur Direktori Backend (Go)
```text
aruna-backend/
├── cmd/
│   └── api/
│       └── main.go
├── internal/
│   ├── config/
│   │   ├── env.go
│   │   ├── database.go
│   │   ├── firebase.go
│   │   └── firestore.go
│   ├── routes/
│   │   └── routes.go
│   ├── middleware/
│   │   ├── auth.go
│   │   ├── rbac.go
│   │   ├── cors.go
│   │   └── logger.go
│   ├── models/
│   │   ├── auth.go
│   │   ├── member.go
│   │   ├── journal.go
│   │   ├── cashflow.go
│   │   ├── forecast.go
│   │   ├── audit.go
│   │   └── response.go
│   ├── controllers/
│   │   ├── auth_controller.go
│   │   ├── member_controller.go
│   │   ├── code_controller.go
│   │   ├── journal_controller.go
│   │   ├── cashflow_controller.go
│   │   ├── forecast_controller.go
│   │   └── audit_controller.go
│   ├── services/
│   │   ├── member_service.go
│   │   ├── code_rotation_service.go
│   │   ├── email_service.go
│   │   ├── journal_service.go
│   │   ├── cashflow_service.go
│   │   ├── forecast_service.go
│   │   └── audit_service.go
│   ├── repositories/
│   │   ├── firestore_member_repo.go
│   │   ├── journal_repo.go
│   │   ├── cashflow_repo.go
│   │   ├── forecast_repo.go
│   │   └── audit_repo.go
│   ├── ai/
│   │   ├── client.go
│   │   ├── loader.go
│   │   ├── verifier.go
│   │   └── rules/
│   │       ├── manifest.json
│   │       └── v1.0.0/
│   │           ├── system_rules.md
│   │           ├── audit_policy.json
│   │           ├── forecast_policy.json
│   │           └── response_schema.json
│   └── utils/
│       ├── money.go
│       ├── hash.go
│       └── validator.go
├── supabase/
│   └── migrations/
│       ├── 20261220140001_init_ledger_schema.sql
│       ├── 20261220140002_rls_policies.sql
│       ├── 20261220140003_ai_forecast_runs.sql
│       └── 20261220140004_sub_ledger_schema.sql
├── .env.example
├── .gitignore
├── go.mod
└── go.sum
```

---

## 3. Spesifikasi Autentikasi & Otorisasi

### 3.1 Alur Verifikasi Token
1. Frontend mengirim `Authorization: Bearer <FirebaseIDToken>`.
2. Middleware `FirebaseAuth` memverifikasi token menggunakan **Firebase Admin SDK** (`VerifyIDToken` — atau `VerifyIDTokenAndCheckRevoked` pada endpoint sensitif).
3. Dari `decoded.UID`, backend mengambil profil & keanggotaan aktif di Firestore (`company_id`, `user_code`, `role`, `scopes`, `status`).
4. Cache keanggotaan di memori/Redis memakai TTL `MEMBER_CACHE_TTL_SECONDS` (disarankan <= 60 detik) dan di-*invalidate* saat Admin melakukan `approve`, `revoke`, atau `delete`.

### 3.2 Kontrak Role & Scope
* **Role:** `admin`, `supervisor`, `staff`.
* **Scope (untuk `staff`):** `sales` (AR), `procurement` (AP), `treasury` (pembayaran & rekonsiliasi), `assets` (aset tetap).
* **Penolakan akses:** `401 Unauthorized` jika token tidak valid/hilang; `403 Forbidden` jika status bukan `active`, di luar `company_id`, atau tidak punya `role`/`scope` yang sesuai.

---

## 4. Desain Firestore (Identitas, Keanggotaan & Rotasi Kode)

* **`users/{firebase_uid}`:** `email`, `display_name`, `user_code`, `created_at`, `updated_at`.
* **`companies/{company_id}`:** `postgres_company_id`, `name`, `active_routine_code_hash`, `routine_cycle_id`, `routine_expires_at`, `active_manual_code_hash`, `manual_cycle_id`, `updated_at`.
* **`company_members/{company_id}_{firebase_uid}`:** `company_id`, `firebase_uid`, `user_code`, `email`, `role`, `scopes` (`[]string`), `status` (`pending` | `active` | `revoked`), `broadcast_opted_in` (`bool`), `joined_at`, `revoked_at`.
* **`code_rotation_logs/{log_id}`:** `company_id`, `rotation_type` (`routine_7d` | `manual_anti_leak`), `cycle_id`, `triggered_by_code`, `recipient_count`, `created_at`.

*Catatan keamanan:* Simpan *hash* (mis. HMAC/SHA-256 dengan `CODE_PEPPER`) bila memungkinkan, dan batasi akses tulis Firestore hanya ke backend Golang.

---

## 5. Broadcast Email (Resend) & Scheduler

* **Library:** `github.com/resend/resend-go/v4`
* **Header Idempotency:** `Idempotency-Key: aruna-code/<company_id>/<cycle_id>/<recipient_email>`
* **Jalur 1 — Rutin (`ROUTINE_CODE_ROTATION_DAYS`, default 7 hari):**
  * Cron/scheduler membuat `cycle_id` baru + kode baru.
  * Mengirim email satu per satu ke **Admin + seluruh karyawan `active`**.
  * Menandai flag re-login wajib untuk **seluruh pengguna termasuk Admin**.
* **Jalur 2 — Manual Anti-Bocor:**
  * Dipicu endpoint `POST /api/v1/codes/rotate-manual` oleh `admin`.
  * Membuat `cycle_id` baru + kode baru, mengirim email ke penerima aktif.
  * **Admin tidak diwajibkan login ulang**; **seluruh karyawan** wajib login/verifikasi ulang.
* **Produksi:** Wajib memakai domain terverifikasi di Resend sebagai `From` (SPF/DKIM/DMARC aktif).

---

## 6. Spesifikasi API Backend (Draft v1.1)

| Method | Endpoint | Role / Guard | Fungsi |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/auth/bootstrap` | Firebase ID Token | Registrasi perusahaan + profil admin awal |
| `POST` | `/api/v1/members/join` | Firebase ID Token | Ajukan masuk perusahaan (`pending`) memakai kode aktif |
| `POST` | `/api/v1/members/{uid}/approve` | `admin` | Setujui user, tetapkan `role`/`scopes`, aktifkan broadcast |
| `DELETE` | `/api/v1/members/{uid}` | `admin` | Cabut/hapus akses user & invalidasi cache |
| `POST` | `/api/v1/codes/rotate-manual` | `admin` | Rotasi kode manual anti-bocor + broadcast Resend |
| `GET` | `/api/v1/journals` | `admin`, `supervisor`, `staff` (scoped) | Daftar jurnal sesuai `company_id` & `scope` |
| `POST` | `/api/v1/journals` | `admin`, `staff` (scoped) | Buat jurnal `draft` |
| `POST` | `/api/v1/journals/{id}/submit` | `admin`, `staff` (scoped) | Ajukan jurnal ke `pending_review` |
| `POST` | `/api/v1/journals/{id}/approve` | `admin` atau `supervisor` | Catat keputusan dual-approval; posting jika keduanya `approved` |
| `POST` | `/api/v1/journals/{id}/reverse` | `admin` | Buat jurnal pembalik untuk jurnal `posted` |
| `GET` | `/api/v1/cashflow/quarterly` | `admin`, `supervisor` | Hitung & ambil agregasi *cashflow* kuartalan deterministik |
| `POST` | `/api/v1/audits/run` | `admin`, `supervisor` | Buat *snapshot* `data_sha256`, panggil Gemini, verifikasi, simpan ke `ai_audit_runs` & `ai_audit_findings` |
| `GET` | `/api/v1/audits/runs` | `admin`, `supervisor` | Riwayat *run* audit AI per `period_id` |
| `GET` | `/api/v1/audits/runs/{run_id}` | `admin`, `supervisor` | Detail *run* audit beserta `summary_json`, `data_sha256`, dan temuan |
| `GET` | `/api/v1/audits/findings` | `admin`, `supervisor` | Daftar temuan AI dengan filter `severity`, `category`, atau `status` |
| `PATCH` | `/api/v1/audits/findings/{finding_id}` | `admin`, `supervisor` | Update status temuan (`open` / `acknowledged` / `resolved` / `false_positive`) + catatan reviewer |
| `POST` | `/api/v1/ai/chat` | `admin`, `supervisor` | Tanya-jawab *read-only* berbasis *snapshot* `run_id` / `period_id` |
| `GET` | `/api/v1/ai/status` | `admin` | Cek provider Gemini, model aktif, `AI_RULES_VERSION`, & checksum aturan |
| `POST` | `/api/v1/forecasts/1q` | `admin`, `supervisor` | Simulasi deterministik 1Q (`conservative`, `base`, `optimistic`) + narasi Gemini terverifikasi |
| `GET` | `/api/v1/forecasts/{id}` | `admin`, `supervisor` | Detail proyeksi 1Q beserta label estimasi & `data_sha256` |

---

## 7. Aturan Database, Transaksi & Tabel AI (Supabase PostgreSQL)

* **Tipe uang:** `NUMERIC(18, 2)` di SQL; di Golang gunakan *integer minor unit* atau `decimal` (hindari `float64`).
* **Dual-Approval Atomik:** Posting hanya sah jika ada baris `approved` dari `admin` dan `supervisor` serta `fiscal_periods.status <> 'locked'`.
* **Immutability & Keseimbangan:** Trigger `trg_guard_journal_period`, `trg_guard_posted_journal_mutation`, `trg_guard_posted_journal_lines`, dan constraint trigger `trg_check_journal_balanced` (`DEFERRABLE INITIALLY DEFERRED`).
* **Tabel tambahan proyeksi 1Q (`ai_forecast_runs`):** Simpan `id`, `company_id`, `period_id`, `horizon_days`, `data_sha256`, `rule_version`, `rules_sha256`, `model_name`, `baseline_json`, `scenarios_json`, `narrative_json`, `triggered_by_code`, `created_at`.
* **RLS:** Aktifkan Row Level Security pada seluruh tabel finansial & AI di Supabase.

---

## 8. Pipeline AI Modular, Gemini API & `verifier.go`
1. **Agregasi & Simulasi Deterministik:** SQL/Go menghitung *cashflow* kuartalan, daftar anomali kandidat, atau simulasi 1Q (*opening cash*, AR/AP jatuh tempo, beban tetap/penyusutan).
2. **Hashing & Aturan:** Backend menghitung `data_sha256` dan memuat aturan aktif dari `internal/ai/rules/<AI_RULES_VERSION>/` (beserta `rules_sha256` dari `manifest.json`).
3. **Pemanggilan Gemini:** `internal/ai/client.go` memanggil Gemini API memakai *structured JSON output* (`response_schema.json`), `context.WithTimeout` (`AI_TIMEOUT_SECONDS`), dan *retry* terbatas (`AI_MAX_RETRIES`).
4. **Verifikasi Output (`verifier.go`):**
   * Validasi `rule_version` dan `data_sha256`.
   * Buang/tolak temuan yang mengutip ID transaksi di luar *allowlist* hasil *query* Postgres.
   * Bandingkan angka ringkasan utama dengan kalkulasi SQL/Go; tolak *run* jika terjadi penyimpangan.
5. **Penyimpanan:** Simpan hasil terverifikasi ke `ai_audit_runs` & `ai_audit_findings` (audit) atau `ai_forecast_runs` (prediksi 1Q).

---

## 9. Konfigurasi Environment (`.env.example`)
```env
APP_ENV=development
APP_PORT=8080

# Supabase PostgreSQL
DATABASE_URL=postgresql://postgres:[PASSWORD]@db.[PROJECT_REF].supabase.co:5432/postgres?sslmode=require

# Firebase Admin SDK, Firestore & Membership Cache
FIREBASE_PROJECT_ID=
FIREBASE_CREDENTIALS_FILE=./secrets/firebase-service-account.json
MEMBER_CACHE_TTL_SECONDS=60

# Resend Broadcast & Rotasi Kode
RESEND_API_KEY=
RESEND_FROM_EMAIL=no-reply@aruna.org
CODE_PEPPER=
ROUTINE_CODE_ROTATION_DAYS=7

# Gemini AI Auditor & 1Q Forecaster (Tuning di ENV + Aturan di Folder)
AI_PROVIDER=gemini
GEMINI_API_KEY=
AI_MODEL=gemini-2.5-flash
AI_TIMEOUT_SECONDS=45
AI_MAX_RETRIES=2
AI_RULES_DIR=./internal/ai/rules
AI_RULES_VERSION=v1.0.0
FORECAST_HORIZON_DAYS=90
AI_ANOMALY_RISK_THRESHOLD=70
```

---

## 10. Rencana Pengujian & Kriteria Lolos
* **Unit Test:** Konversi nominal uang, validasi dual-approval (`admin` + `supervisor`), generator `Idempotency-Key`, dan `verifier.go` (penolakan ID fiktif & *drift* angka).
* **Integration Test (Postgres):** Blokir edit/hapus jurnal `posted`, blokir mutasi periode `locked`, dan gagalnya *posting* jurnal tidak seimbang.
* **Security & Auth Test:** Penolakan token kedaluwarsa, isolasi antar `company_id`, dan pencabutan akses mantan karyawan tanpa menunggu rotasi kode.
* **Audit & Forecast Reproducibility Test:** Dua kali *run* atas data kuartal yang sama menghasilkan `data_sha256` dan `rules_sha256` identik.