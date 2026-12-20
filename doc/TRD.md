# Technical Requirements Document (TRD) — **aruna.org**

**Versi:** 1.0  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Target Workspace / Repo:** Backend Golang + Supabase PostgreSQL + Firebase Auth/Firestore + Resend  

---

## 1. Ringkasan Arsitektur Teknis
**aruna.org** memakai arsitektur hibrida yang memisahkan identitas/keanggotaan dari buku besar keuangan:
* **Backend API & Worker:** Golang (Go), struktur modular berlapis (`cmd/api`, `internal/config`, `internal/routes`, `internal/middleware`, `internal/models`, `internal/controllers`, `internal/services`, `internal/repositories`, `internal/utils`, `migrations/`).
* **Identity & Membership:** Firebase Authentication (Google Sign-In) + Cloud Firestore (`users`, `companies`, `company_members`, rotasi kode).
* **Ledger & Audit DB:** Supabase PostgreSQL sebagai *single source of truth* keuangan (`NUMERIC(18, 2)`, *composite FK*, *trigger*, `audit_logs`, `ai_audit_runs`, `ai_audit_findings`).
* **Email Broadcast:** Resend (`github.com/resend/resend-go/v4`) dengan header `Idempotency-Key`.
* **AI Auditor:** Pemanggilan LLM dengan *structured JSON output* di atas *snapshot* & agregasi deterministik (bukan penghitung nominal uang).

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
│   │   ├── audit.go
│   │   └── response.go
│   ├── controllers/
│   │   ├── auth_controller.go
│   │   ├── member_controller.go
│   │   ├── code_controller.go
│   │   ├── journal_controller.go
│   │   ├── cashflow_controller.go
│   │   └── audit_controller.go
│   ├── services/
│   │   ├── member_service.go
│   │   ├── code_rotation_service.go
│   │   ├── email_service.go
│   │   ├── journal_service.go
│   │   ├── cashflow_service.go
│   │   ├── audit_service.go
│   │   └── ai_client.go
│   ├── repositories/
│   │   ├── firestore_member_repo.go
│   │   ├── journal_repo.go
│   │   ├── cashflow_repo.go
│   │   └── audit_repo.go
│   └── utils/
│       ├── money.go
│       ├── hash.go
│       └── validator.go
├── migrations/
│   ├── 001_init_ledger_schema.sql
│   └── 002_rls_policies.sql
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
4. Cache keanggotaan di memori/Redis memakai TTL singkat (disarankan <= 60 detik) dan di-*invalidate* saat Admin melakukan `approve`, `revoke`, atau `delete`.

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

*Catatan keamanan:* Jangan simpan kode mentah tanpa kebutuhan verifikasi; simpan *hash* (mis. SHA-256/HMAC dengan *pepper* di env) bila memungkinkan, dan batasi akses tulis Firestore hanya ke backend Golang.

---

## 5. Broadcast Email (Resend) & Scheduler

* **Library:** `github.com/resend/resend-go/v4`
* **Header Idempotency:** `Idempotency-Key: aruna-code/<company_id>/<cycle_id>/<recipient_email>`
* **Jalur 1 — Rutin 7 Hari:**
  * Cron/scheduler tiap 7 hari membuat `cycle_id` baru + kode baru.
  * Mengirim email satu per satu ke **Admin + seluruh karyawan `active`**.
  * Menandai flag re-login wajib untuk **seluruh pengguna termasuk Admin**.
* **Jalur 2 — Manual Anti-Bocor:**
  * Dipicu endpoint `POST /api/v1/companies/{id}/codes/rotate-manual` oleh `admin`.
  * Membuat `cycle_id` baru + kode baru, mengirim email ke penerima aktif.
  * **Admin tidak diwajibkan login ulang**; **seluruh karyawan** wajib login/verifikasi ulang.
* **Produksi:** Wajib memakai domain terverifikasi di Resend sebagai `From` (SPF/DKIM/DMARC aktif).

---

## 6. Spesifikasi API Backend (Draft v1)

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
| `POST` | `/api/v1/audits/run` | `admin`, `supervisor` | Buat `snapshot` `data_sha256`, panggil AI Auditor, simpan temuan |

---

## 7. Aturan Database & Transaksi (Supabase PostgreSQL)

* **Tipe uang:** `NUMERIC(18, 2)` di SQL; di Golang gunakan *integer minor unit* atau `decimal` (hindari `float64`).
* **Dual-Approval Atomik:** Endpoint approval membungkus insert/upsert ke `journal_approvals` dan pengecekan status dalam satu transaksi DB. Status menjadi `posted` **hanya jika** ada baris `approved` dari `admin` dan `supervisor` serta `fiscal_periods.status <> 'locked'`.
* **Immutability & Keseimbangan:** Trigger `trg_guard_journal_period`, `trg_guard_posted_journal_mutation`, `trg_guard_posted_journal_lines`, dan constraint trigger `trg_check_journal_balanced` (`DEFERRABLE INITIALLY DEFERRED`).
* **RLS:** Aktifkan Row Level Security pada seluruh tabel finansial di Supabase; koneksi backend memakai *service/server connection* terkelola dengan *pooling* yang sesuai *runtime* Go.

---

## 8. Integrasi AI Auditor
1. Backend menjalankan *query* agregasi kuartalan + daftar jurnal/anomali kandidat dari Postgres.
2. Backend menghitung `data_sha256` dari payload terverifikasi.
3. `ai_client.go` memanggil LLM dengan *timeout* ketat dan *structured JSON schema* (hanya mengembalikan narasi, daftar temuan dengan referensi ID, dan *checklist* audit).
4. Hasil disimpan ke `ai_audit_runs` dan `ai_audit_findings` untuk ditinjau `admin` dan `supervisor`.

---

## 9. Konfigurasi Environment (`.env.example`)
```env
APP_ENV=development
APP_PORT=8080

# Supabase PostgreSQL
DATABASE_URL=postgresql://postgres:[PASSWORD]@db.[PROJECT_REF].supabase.co:5432/postgres?sslmode=require

# Firebase Admin SDK & Firestore
FIREBASE_PROJECT_ID=
FIREBASE_CREDENTIALS_FILE=./secrets/firebase-service-account.json
MEMBER_CACHE_TTL_SECONDS=60

# Resend Broadcast
RESEND_API_KEY=
RESEND_FROM_EMAIL=no-reply@aruna.org
CODE_PEPPER=

# AI Auditor
AI_PROVIDER_API_KEY=
AI_MODEL=
AI_PROMPT_VERSION=v1.0
```

---

## 10. Rencana Pengujian & Kriteria Lolos
* **Unit Test:** Konversi nominal uang, validasi dual-approval (`admin` + `supervisor`), dan generator `Idempotency-Key`.
* **Integration Test (Postgres):** Verifikasi blokir edit/hapus jurnal `posted`, blokir mutasi periode `locked`, dan gagalnya *posting* jurnal tidak seimbang.
* **Security & Auth Test:** Penolakan token kedaluwarsa, isolasi antar `company_id`, dan pencabutan akses mantan karyawan tanpa menunggu rotasi kode.
* **Audit Reproducibility Test:** Dua kali *run* atas data kuartal yang sama menghasilkan `data_sha256` identik.