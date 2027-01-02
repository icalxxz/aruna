# TODO & Progress Implementasi — **Aruna**

**Terakhir diperbarui:** 20 Desember 2026  
**Acuan:** `PRD.md` v1.1, `TRD.md` v1.1, `AFD.md` v1.1, `BSD.md` v1.1  
**Status Build & Test:** `go build ./...` PASS, `go test -v ./internal/...` PASS, `go test -tags=integration -v ./internal/repositories/...` PASS (live Supabase PostgreSQL)  
**Status Kredensial Eksternal:** Seluruh 4 tes API key (`GEMINI_API_KEY`, `DATABASE_URL`, `RESEND_API_KEY`, `FIREBASE_*`) sudah terverifikasi jalan oleh pemilik proyek.

---

## Ringkasan Progress

| Fase                                                                                               | Status             | Keterangan                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| :------------------------------------------------------------------------------------------------- | :----------------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| **Fondasi Dasar (Scaffolding, Config, Models, Utils, AI Rules & Verifier, Migrations, HTTP Base)** | Selesai            | Semua komponen inti sudah dibuat tanpa ketergantungan kredensial eksternal                                                                                                                                                                                                                                                                                                                                                                                                      |
| **Fase 1 (Integrasi Eksternal Auth, Firestore, Resend & DB)**                                      | Selesai            | `pgxpool`, Firebase Admin/Firestore, `auth_controller`, `code_rotation_service`, scheduler `RotateRoutine`, `member_controller`, `code_controller`, & uji integrasi live RLS/trigger di Supabase selesai                                                                                                                                                                                                                                                                        |
| **Fase 2 (Ledger, AR/AP, Dual-Approval & Reversal)**                                               | Selesai            | `journal_repo`/`service`/`controller`, migrasi sub-ledger `004_sub_ledger_schema.sql`, `cashflow_repo`/`service`/`controller`, `audit_log_repo`, seluruh endpoint CRUD & operasional sub-ledger (`parties`, `dimensions`, `tax-codes`, `fx-rates`, `documents`, `attachments`, `payments` + auto draft journal, `bank-accounts`, `bank-transactions`, `reconciliations`, `fixed-assets`, `depreciations`), routing RBAC/scope, unit test, & uji integrasi live Supabase selesai |
| **Fase 3 (Rekonsiliasi, Gemini API Client, Audit & 1Q Forecast)**                                  | Selesai (Core API) | `ai/client.go`, `audit_service`, `audit_repo`/`controller` (`/audits/*`, `/ai/chat`), `forecast_service`, `forecast_repo`/`controller` (`/forecasts/1q`), & unit test selesai                                                                                                                                                                                                                                                                                                   |

---

## Bagian Dasar yang Sudah Dikerjakan (`[x]`)

### 1. Konfigurasi & Environment

- [x] Perbarui `.env.example` sesuai TRD v1.1 (`DATABASE_URL`, Firebase, `MEMBER_CACHE_TTL_SECONDS`, Resend, `CODE_PEPPER`, `ROUTINE_CODE_ROTATION_DAYS`, Gemini API, `AI_RULES_DIR`, `AI_RULES_VERSION`, `FORECAST_HORIZON_DAYS`, `AI_ANOMALY_RISK_THRESHOLD`).
- [x] Implementasi `internal/config/env.go` (`Load()` + validasi tipe/rentang + `ValidateProduction()` yang menolak `onboarding@resend.dev` di produksi).

### 2. Core Utilities & Unit Tests

- [x] `internal/utils/money.go` — tipe `Money` (`int64` minor unit / `NUMERIC(18, 2)`, tanpa `float64`), `ParseMoney()`, `String()`, `IsBalanced()`.
- [x] `internal/utils/hash.go` — `SHA256Hex()`, `HashCompanyCode()` & `VerifyCompanyCode()` (HMAC-SHA256 _constant-time_), `BuildIdempotencyKey()`.
- [x] `internal/utils/validator.go` — `IsValidEmail()`, `IsValidSHA256()`, `IsNonEmpty()`.
- [x] `internal/utils/money_test.go` — unit test untuk parsing nominal, keseimbangan debit/kredit, HMAC kode perusahaan, dan format `Idempotency-Key` (**PASS**).

### 3. Domain Models

- [x] `internal/models/auth.go` — `Role`, `Scope`, `MemberStatus`, `AuthContext`, `HasScope()`.
- [x] `internal/models/member.go` — `CompanyMember`, `CodeRotationType`, `CodeRotationLog`.
- [x] `internal/models/journal.go` — `JournalStatus`, `ApprovalDecision`, `JournalEntry`, `JournalLine`, `JournalApproval`.
- [x] `internal/models/cashflow.go` — `QuarterlyCashflow`.
- [x] `internal/models/forecast.go` — `ForecastScenarioKey`, `ForecastRun`.
- [x] `internal/models/audit.go` — `FindingStatus`, `AuditRun`, `AuditFinding`.
- [x] `internal/models/response.go` — `APIResponse` & helper `WriteJSON()`.

### 4. AI Rules Modular, Loader & Verifier (Anti-Halusinasi)

- [x] `internal/ai/rules/manifest.json` — versi aktif `v1.0.0`.
- [x] `internal/ai/rules/v1.0.0/system_rules.md` — aturan _grounding_ mutlak, larangan fabrikasi, _immutability_, dan label estimasi 1Q.
- [x] `internal/ai/rules/v1.0.0/audit_policy.json` — ambang anomali, kategori & _severity_ temuan.
- [x] `internal/ai/rules/v1.0.0/forecast_policy.json` — parameter skenario _conservative_, _base_, _optimistic_ (dalam basis points).
- [x] `internal/ai/rules/v1.0.0/response_schema.json` — JSON Schema ketat untuk _structured output_.
- [x] `internal/ai/loader.go` — `LoadRules()` memuat seluruh aturan versi aktif dan menghitung checksum deterministik `rules_sha256`.
- [x] `internal/ai/verifier.go` — `VerifyAuditOutput()` memvalidasi `rule_version`, `data_sha256`, _allowlist_ ID transaksi, dan kesesuaian `reported_net_cashflow` terhadap _ground truth_ DB.
- [x] `internal/ai/verifier_test.go` — unit test loader & penolakan ID fiktif, _drift_ nominal, mismatch `rule_version`, dan mismatch `data_sha256` (**PASS**).

### 5. Migrasi Database (Supabase PostgreSQL) & RLS

- [x] `supabase/migrations/20261220140001_init_ledger_schema.sql` — tabel `companies`, `fiscal_periods`, `accounts`, `journal_entries`, `journal_lines`, `journal_approvals`, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `audit_logs`, plus trigger `trg_guard_journal_period`, `trg_guard_posted_journal_mutation`, `trg_guard_posted_journal_lines`, dan constraint trigger `trg_check_journal_balanced` (`DEFERRABLE INITIALLY DEFERRED`).
- [x] `supabase/migrations/20261220140002_rls_policies.sql` — aktifkan RLS & _policy_ isolasi tenant berbasis `app.current_company_id`.
- [x] `supabase/migrations/20261220140003_ai_forecast_runs.sql` — tabel `ai_forecast_runs` + RLS.

### 6. HTTP Middleware, Routing Dasar & Entry Point

- [x] `internal/middleware/logger.go` — logging method, path, status, dan latensi.
- [x] `internal/middleware/cors.go` — header CORS dasar untuk dashboard web.
- [x] `internal/middleware/auth.go` — interface `TokenVerifier`, `FirebaseAuth()` middleware (menolak token kosong/invalid `401` dan status non-`active` `403`).
- [x] `internal/middleware/rbac.go` — `RequireRoles()` dan `RequireScope()`.
- [x] `internal/routes/routes.go` — endpoint aktif `GET /health` & `GET /api/v1/ai/status` (tanpa membocorkan API key), plus _scaffold_ route TRD v1.1 (`501 Not Implemented`).
- [x] `cmd/api/main.go` — mengganti prototipe Todo dengan bootstrap HTTP server **Aruna** (load config, validasi produksi, load AI rules, graceful shutdown).

### 7. Klien Gemini, Layanan Email Resend & Cache Keanggotaan

- [x] `internal/ai/client.go` — klien REST Gemini API dengan _structured JSON output_ (`responseSchema`), `systemInstruction`, `AI_TIMEOUT_SECONDS`, `AI_MAX_RETRIES` + _backoff_ (`GenerateAudit`, `GenerateChat`).
- [x] `internal/ai/client_test.go` — unit test alur `GenerateAudit` → `VerifyAuditOutput` dan retry pada error 429 (**PASS**).
- [x] `internal/services/email_service.go` — layanan broadcast email Resend dengan `Idempotency-Key`, format email rutin 7-harian & manual anti-bocor, serta penolakan `onboarding@resend.dev` di produksi.
- [x] `internal/services/email_service_test.go` — unit test header `Authorization`, `Idempotency-Key`, dan guard produksi (**PASS**).
- [x] `internal/middleware/cache.go` — `MemberCache` _thread-safe_ ber-TTL (`MEMBER_CACHE_TTL_SECONDS`) + `Invalidate()` saat user dicabut/dihapus.
- [x] `internal/middleware/auth_test.go` — unit test `FirebaseAuth` (401/403/200), `RequireRoles`, `RequireScope`, serta TTL & invalidasi `MemberCache` (**PASS**).
- [x] Wiring `GeminiClient`, `EmailService`, dan `MemberCache` ke `internal/routes/routes.go` & `cmd/api/main.go` (termasuk field `email_configured` di `GET /api/v1/ai/status`).

### 8. Integrasi `pgxpool` (Supabase PostgreSQL) & Firebase Admin SDK / Firestore

- [x] Instal dependensi `github.com/jackc/pgx/v5`, `firebase.google.com/go/v4`, `cloud.google.com/go/firestore`, `google.golang.org/api/option` (catatan: `firebase.google.com/go/v4@v4.23.0` menaikkan directive `go` di `go.mod` menjadi `1.26.0`).
- [x] `internal/config/database.go` — `NewPostgresPool()` (`pgxpool` + `Ping` timeout 10s).
- [x] `internal/config/firebase.go` — `NewFirebaseApp()` & `NewFirebaseAuthClient()`.
- [x] `internal/config/firestore.go` — `NewFirestoreClient()`.
- [x] `internal/repositories/firestore_member_repo.go` — `GetMemberByUID()`, `UpsertMember()`, `RevokeMember()`, `RecordCodeRotationLog()`.
- [x] `internal/services/auth_verifier.go` — `FirebaseTokenVerifier` (implementasi `middleware.TokenVerifier` memakai Firebase Auth + `FirestoreMemberRepo` + `MemberCache`).
- [x] Wiring koneksi live opsional ke `cmd/api/main.go` & `internal/routes/routes.go` (termasuk `GET /health/db` untuk readiness check Postgres dan field `db_connected`, `firebase_configured` di `GET /health`).

### 9. Code Rotation Service & Controller Phase 1

- [x] `internal/services/code_rotation_service.go` — rotasi rutin (`routine_7d`: admin + staf wajib login ulang, `ExpiresAt` sesuai `ROUTINE_CODE_ROTATION_DAYS`) & manual anti-bocor (`manual_anti_leak`: hanya staf wajib login ulang), hash HMAC-SHA256 `CODE_PEPPER`, kirim email satu per satu via Resend, dan catat `code_rotation_logs`.
- [x] `internal/services/code_rotation_service_test.go` — unit test kebijakan re-login rutin vs manual, _partial failure_ pengiriman email, dan logging (**PASS**).
- [x] `internal/controllers/code_controller.go` — `POST /api/v1/codes/rotate-manual` (dilindungi `FirebaseAuth` + `RequireRoles(admin)`).
- [x] `internal/controllers/member_controller.go` — `POST /api/v1/members/{uid}/approve` & `DELETE /api/v1/members/{uid}` (langsung memanggil `MemberCache.Invalidate(uid)` saat dicabut).
- [x] `internal/controllers/code_controller_test.go` — unit test approve, revoke + invalidasi cache seketika, dan rotasi manual (**PASS**).
- [x] Wiring `CodeController` & `MemberController` ke `internal/routes/routes.go` & `cmd/api/main.go`.

### 10. Core Ledger Dual-Approval & Simulasi Deterministik 1Q

- [x] `internal/services/journal_service.go` — validasi keseimbangan debit/kredit (`ValidateBalancedLines`), `CreateDraft()`, `Submit()`, `DecideApproval()` (_dual-approval_ `admin` + `supervisor`, hak veto supervisor dengan alasan wajib), dan `BuildReversal()`.
- [x] `internal/services/journal_service_test.go` — unit test siklus `draft` → `pending_review` → `rejected` (veto) → _resubmit_ → `posted` → _reversal_ (**PASS**).
- [x] `internal/controllers/journal_controller.go` — handler `CreateDraft`, `Submit`, `Approve`, `Reverse`.
- [x] `internal/services/forecast_service.go` — `ComputeDeterministic1Q()` memakai integer minor units & basis points (`bps / 10000`, tanpa `float64`), 3 skenario (`conservative`, `base`, `optimistic`), label `is_estimate: true`, dan hash `data_sha256`.
- [x] `internal/services/forecast_service_test.go` — unit test _reproducibility_ `data_sha256`, urutan skenario, dan kalkulasi eksak (**PASS**).

### 11. Prioritas Utama: Postgres Journal Repo, RBAC Routes & AI Audit Pipeline

- [x] `internal/repositories/journal_repo.go` — implementasi `services.JournalRepository` memakai `pgxpool`, transaksi atomik (`CreateJournal`), filter ketat `company_id`, dan konversi `NUMERIC(18,2)` ↔ `utils.Money` via string eksak (tanpa `float64`).
- [x] Tambah `List()` di `journal_service.go` & `journal_controller.go`.
- [x] Wiring `JournalController` ke `internal/routes/routes.go` & `cmd/api/main.go` dengan guard `FirebaseAuth` + `RequireRoles` sesuai TRD v1.1 (`GET/POST /api/v1/journals`, `submit`, `approve`, `reverse`).
- [x] `internal/services/audit_service.go` — pipeline audit AI grounded: snapshot `QuarterlyCashflow` + `data_sha256` → Gemini structured output → gerbang `ai.VerifyAuditOutput` sebelum simpan.
- [x] `internal/services/audit_service_test.go` — memastikan output halusinasi (ID transaksi fiktif) ditolak dan **tidak pernah disimpan** (**PASS**).

### 12. Penyelesaian Fase 1: Onboarding Auth & Scheduler Rotasi Kode Rutin

- [x] `internal/models/member.go` — tambah `CompanyProfile` untuk dokumen Firestore `companies/{company_id}`.
- [x] `internal/services/auth_verifier.go` — tambah `VerifiedIdentity` & `VerifyIDToken()` untuk verifikasi token mentah pada alur _bootstrap_/_join_.
- [x] `internal/repositories/firestore_member_repo.go` — tambah `SaveCompany()`, `GetCompany()`, `ListCompanies()`, dan `ListBroadcastRecipients()`.
- [x] `internal/controllers/auth_controller.go` — implementasi `POST /api/v1/auth/bootstrap` (registrasi perusahaan + admin aktif + kode awal di-hash `CODE_PEPPER`) & `POST /api/v1/members/join` (validasi kode aktif & kedaluwarsa, status `pending`).
- [x] `internal/controllers/auth_controller_test.go` — unit test _bootstrap_, penolakan kode salah (`403`), dan _join_ valid (`202 pending`) (**PASS**).
- [x] `internal/services/code_rotation_scheduler.go` — _background scheduler_ berkala untuk `RotateRoutine` (`ROUTINE_CODE_ROTATION_DAYS`) bagi perusahaan yang masa aktif kodenya sudah habis.
- [x] `internal/services/code_rotation_scheduler_test.go` — unit test hanya merotasi perusahaan yang _due_ (**PASS**).

### 13. Penyelesaian Fase 2: Migrasi Sub-Ledger, Cashflow Kuartalan & Audit Logs

- [x] `supabase/migrations/20261220140004_sub_ledger_schema.sql` — 14 tabel sub-ledger (`parties`, `dimensions`, `tax_codes`, `fx_rates`, `attachments`, `documents`, `document_lines`, `payments`, `payment_allocations`, `bank_accounts`, `bank_transactions`, `reconciliation_matches`, `fixed_assets`, `depreciation_entries`) lengkap dengan RLS & _policy_ isolasi tenant.
- [x] `internal/repositories/audit_log_repo.go` — `PostgresAuditLogRepo` untuk pencatatan _append-only_ ke `audit_logs`, di-wire ke `JournalController` untuk mutasi jurnal (`create_draft`, `submit`, `approval_decision`, `reverse`).
- [x] `internal/repositories/cashflow_repo.go` — agregasi deterministik `opening_cash`, `cash_inflow`, `cash_outflow`, `net_cashflow`, `closing_cash`, dan `transaction_ids` dari PostgreSQL via string eksak (tanpa `float64`).
- [x] `internal/services/cashflow_service.go` — `GetQuarterly()` & `ComputeCashflowSHA256()` deterministik.
- [x] `internal/services/cashflow_service_test.go` — unit test reprodusibilitas `data_sha256` dan kalkulasi eksak (**PASS**).
- [x] `internal/controllers/cashflow_controller.go` — handler `GET /api/v1/cashflow/quarterly?period_id=...` (guard `admin`, `supervisor`).

### 14. Penyelesaian Fase 3: Audit & Forecast Repo/Controller & Wiring Penuh

- [x] `internal/repositories/audit_repo.go` — `SaveAuditRun` (atomik), `ListAuditRuns`, `GetAuditRunByID`, `ListFindings`, dan `UpdateFindingStatus`.
- [x] `internal/controllers/audit_controller.go` — handler `/api/v1/audits/run`, `/api/v1/audits/runs`, `/api/v1/audits/runs/{run_id}`, `/api/v1/audits/findings`, `PATCH /api/v1/audits/findings/{finding_id}`, dan `POST /api/v1/ai/chat`.
- [x] `internal/repositories/forecast_repo.go` — `SaveForecastRun` & `GetForecastRunByID` (`ai_forecast_runs`).
- [x] `internal/controllers/forecast_controller.go` — handler `POST /api/v1/forecasts/1q` (menghubungkan `ComputeDeterministic1Q` + narasi Gemini berlabel estimasi) & `GET /api/v1/forecasts/{id}`.
- [x] `internal/controllers/audit_forecast_controller_test.go` — unit test `Create1Q` dan `UpdateFinding` (termasuk penolakan status tidak valid `400`) (**PASS**).
- [x] Wiring seluruh controller baru, repository, dan `CodeRotationScheduler` ke `internal/routes/routes.go` & `cmd/api/main.go`.

### 15. Audit Trail Non-Jurnal & Integration Test Supabase PostgreSQL

- [x] `internal/controllers/member_controller.go` — menambahkan pencatatan `audit_logs` untuk `member.approve` dan `member.revoke` (memperbaiki unused import `repositories`).
- [x] `internal/controllers/code_controller.go`, `audit_controller.go`, `forecast_controller.go` — pencatatan `audit_logs` untuk `code.rotate_manual`, `audit.run`, `audit.finding_update`, dan `forecast.create_1q`.
- [x] `cmd/api/main.go` — wiring `PostgresAuditLogRepo` ke seluruh controller (`journalCtrl`, `memberCtrl`, `codeCtrl`, `auditCtrl`, `forecastCtrl`).
- [x] `internal/controllers/code_controller_test.go` & `internal/controllers/audit_forecast_controller_test.go` — menambahkan verifikasi pencatatan `audit_logs` untuk seluruh mutasi non-jurnal (**PASS**).
- [x] `internal/repositories/ledger_integration_test.go` (build tag `integration`) — uji integrasi live di Supabase PostgreSQL untuk:
  - `trg_guard_journal_period` (tolak mutasi pada periode `locked`).
  - `trg_check_journal_balanced` (tolak jurnal tidak seimbang & tanpa _dual-approval_ saat commit).
  - `trg_guard_posted_journal_mutation` (tolak `UPDATE` isi & `DELETE` jurnal `posted`, izinkan transisi `posted -> reversed`).
  - `trg_guard_posted_journal_lines` (tolak modifikasi baris jurnal `posted`).
  - RLS `rowsecurity = true` pada 10 tabel inti dan isolasi tenant `app.current_company_id` pada role `authenticated`. (**PASS**).

### 16. Penyelesaian Penuh Fase 2: Sub-Ledger AR/AP, Treasury, Bank Reconciliation & Fixed Assets

- [x] `internal/models/subledger.go` — model domain untuk seluruh 14 tabel sub-ledger (`Party`, `Dimension`, `TaxCode`, `FXRate`, `Attachment`, `Document`, `DocumentLine`, `Payment`, `PaymentAllocation`, `BankAccount`, `BankTransaction`, `ReconciliationMatch`, `FixedAsset`, `DepreciationEntry`).
- [x] `internal/repositories/subledger_master_repo.go` — persistence `parties` (`ListParties`, `GetPartyByID`, `CreateParty`, `UpdateParty` dengan `RETURNING code, created_at`), `dimensions`, `tax_codes`, dan `fx_rates`.
- [x] `internal/repositories/subledger_ops_repo.go` — persistence `documents` + `document_lines` (`GetDocumentByID`), `attachments`, `payments`, `payment_allocations` (atomik dengan _row lock_ `FOR UPDATE`, validasi anti-_over-allocation_ pada payment & document, dan update status `partially_paid`/`paid`), `bank_accounts`, `bank_transactions`, `reconciliation_matches` (validasi status `unmatched`), `fixed_assets`, dan `depreciation_entries`.
- [x] `internal/controllers/subledger_master_controller.go` — CRUD master data (`/api/v1/parties`, `/dimensions`, `/tax-codes`, `/fx-rates`), mempertahankan `is_active` pada `PATCH /parties/{id}` bila tidak dikirim, validasi desimal positif `rate_numeric` (tanpa `float64`), dan pencatatan `audit_logs`.
- [x] `internal/controllers/subledger_doc_controller.go` — CRUD & _lifecycle_ `/api/v1/documents` (`GET` list/detail, `POST`, `PATCH /{id}/status`) dengan filter & guard _scope_ ketat (`sales` vs `procurement`), validasi transisi status (`void`/`paid` terkunci), penjumlahan otomatis line & pajak, serta `/api/v1/attachments` (validasi SHA-256 & default `content_type`).
- [x] `internal/controllers/subledger_treasury_controller.go` — endpoint `/api/v1/payments`, `/payments/{id}/allocations`, `/bank-accounts`, `/bank-transactions`, dan `/reconciliations`, dilengkapi opsi pembuatan _draft_ jurnal seimbang otomatis (`create_journal_draft: true`) melalui `JournalDraftCreator` (`JournalService`) saat pencatatan pembayaran.
- [x] `internal/controllers/subledger_asset_controller.go` — endpoint `/api/v1/fixed-assets` dan `/fixed-assets/{id}/depreciations` dengan kalkulasi penyusutan _straight-line_ bulanan berbasis integer minor unit (tanpa `float64`).
- [x] `internal/routes/routes.go` & `cmd/api/main.go` — wiring seluruh 4 controller sub-ledger, `SetAuditLogger`, `SetJournalCreator(journalSvc)`, serta helper `withRolesAndStaffScope` (menjaga _scope_ `treasury`/`assets` untuk `staff` sambil mengizinkan akses _read-only_ bagi `supervisor`).
- [x] `internal/controllers/subledger_controller_test.go` — unit test isolasi tenant `company_id`, preservasi `is_active`, validasi FX, _scope_ `sales`/`procurement`/`assets`, transisi status dokumen, auto _draft_ journal pada payment, penyusutan _straight-line_, dan pencatatan `audit_logs` (**PASS**).
- [x] `internal/routes/routes_subledger_test.go` — unit test RBAC & _scope_ di level router untuk seluruh domain sub-ledger (**PASS**).
- [x] `internal/repositories/subledger_integration_test.go` (build tag `integration`) — uji integrasi live di Supabase PostgreSQL: verifikasi RLS aktif pada seluruh 14 tabel sub-ledger + alur _end-to-end_ master data, dokumen + lines, alokasi pembayaran + guard _over-allocation_, rekonsiliasi bank + guard duplikasi, aset tetap + penyusutan, dan lampiran (**PASS**).

### 17. Audit & Perbaikan Autentikasi Sub-Ledger, Structured 401 & Alur Refresh Token

- [x] Verifikasi seluruh route Sub-Ledger (`parties`, `documents`, `attachments`, `payments`, `bank-accounts`, `bank-transactions`, `reconciliations`, `fixed-assets`, `depreciations`) menggunakan chain middleware `FirebaseAuth` yang konsisten dengan endpoint lain dan tidak pernah memicu OTP/Resend.
- [x] Verifikasi gate OTP (`aruna_session` cookie HttpOnly, TTL 7 hari) hanya berlaku di `GET /api/v1/auth/me` saat rehidrasi sesi/login awal sehingga refresh Firebase ID token (1 jam) tidak memicu ulang pengiriman OTP email; `GET /api/v1/auth/otp/status` bersifat _read-only_.
- [x] `internal/middleware/auth.go` — tambah sentinel error (`ErrTokenExpired`, `ErrTokenRevoked`, `ErrTokenInvalid`, `ErrMemberNotFound`, `ErrMemberLookup`), `ExtractBearerToken()` (case-insensitive `Bearer` + deteksi header hilang/malformed/kosong), `ClassifyAuthError()` (response terstruktur `TOKEN_EXPIRED`, `TOKEN_REVOKED`, `MISSING_TOKEN`, `MALFORMED_AUTH_HEADER`, `EMPTY_TOKEN`, `UNAUTHORIZED`, `MEMBER_NOT_FOUND`, `AUTH_BACKEND_ERROR`, `MEMBER_INACTIVE`), dan `SanitizeAuthError()` untuk logging backend non-sensitif (tanpa mencetak token/secret).
- [x] `internal/services/auth_verifier.go` — tambah `wrapVerifyTokenError()` memakai `auth.IsIDTokenExpired()` / `auth.IsIDTokenRevoked()` serta pemisahan error lookup Firestore (`ErrMemberNotFound` / `ErrMemberLookup`) agar kegagalan DB/Firestore tidak lagi tersamarkan sebagai `401 invalid or expired token`.
- [x] `internal/controllers/auth_controller.go` — samakan `authenticateRaw()` agar memakai `middleware.ExtractBearerToken()`, `middleware.ClassifyAuthError()`, dan `middleware.SanitizeAuthError()` sehingga `/api/v1/auth/*` dan seluruh endpoint Sub-Ledger memiliki format error 401 dan logging yang konsisten.
- [x] `internal/middleware/auth_test.go` — perluas unit test untuk seluruh kode error terstruktur (`401`/`403`/`503`), header `bearer` case-insensitive, serta sanitasi token pada log (**PASS**).

---

## Pekerjaan Selanjutnya (`[ ]`)

Seluruh item di **Fondasi Dasar**, **Fase 1**, **Fase 2 (termasuk Sub-Ledger AR/AP & Operasional)**, dan **Fase 3 (Core API)** pada `PRD.md` v1.1 & `TRD.md` v1.1 sudah selesai dan lulus verifikasi (`go build ./...`, `go test -v ./internal/...`, dan `go test -tags=integration -v ./internal/repositories/...`).

Item opsional lanjutan (di luar cakupan wajib v1.1):

- [ ] Review & commit perubahan lokal (`git status`) ke branch kerja / PR.
- [ ] Pembersihan file sementara lokal (`test.html`) bila sudah tidak dipakai.
- [ ] Penambahan endpoint manajemen `fiscal_periods` / `accounts` (Chart of Accounts) dan _delete/update_ lanjutan untuk dimensi, _tax codes_, _fixed assets_ bila dibutuhkan dashboard frontend.
- [ ] Uji _end-to-end_ HTTP server live dengan Firebase ID Token asli, Resend domain produksi, dan Gemini API key pada environment staging.

---

## Cara Pengetesan Backend

### 1. Build & Unit Test (Tanpa Kredensial Eksternal)

```bash
go build ./...
go test -v ./internal/...
```

### 2. Jalankan Server Secara Lokal

Pastikan `.env` sudah terisi (mengacu ke `.env.example`), lalu jalankan:

```bash
go run ./cmd/api
```

### 3. Uji Endpoint Publik (Cek Kesiapan Server & DB)

```bash
curl http://localhost:8080/health
curl http://localhost:8080/health/db
curl http://localhost:8080/api/v1/ai/status
```

### 4. Uji Endpoint Terproteksi (Dengan Firebase ID Token)

Ganti `<TOKEN>` dengan Firebase ID Token yang valid:

```bash
# Onboarding perusahaan & admin awal
curl -X POST http://localhost:8080/api/v1/auth/bootstrap \
  -H "Authorization: Bearer <TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"company_name":"PT Aruna"}'

# Daftar jurnal (memerlukan member aktif)
curl http://localhost:8080/api/v1/journals \
  -H "Authorization: Bearer <TOKEN>"

# Simulasi forecast 1Q deterministik
curl -X POST http://localhost:8080/api/v1/forecasts/1q \
  -H "Authorization: Bearer <TOKEN>" \
  -H "Content-Type: application/json" \
  -d '{"period_id":"<PERIOD_ID>","opening_cash":"100000.00","scheduled_ar":"50000.00","scheduled_ap":"30000.00","fixed_opex":"20000.00"}'
```

### 5. Catatan Migrasi Database

Jalankan migrasi SQL di folder `supabase/migrations/` ke Supabase menggunakan CLI (`npx supabase db push --remote`) atau secara berurutan di Supabase SQL Editor sebelum menguji endpoint berbasis Postgres:

1. `supabase/migrations/20261220140001_init_ledger_schema.sql`
2. `supabase/migrations/20261220140002_rls_policies.sql`
3. `supabase/migrations/20261220140003_ai_forecast_runs.sql`
4. `supabase/migrations/20261220140004_sub_ledger_schema.sql`
