# GDGoC_BE — \*\*\*\* Backend

Backend service berbasis **Golang** untuk platform dashboard keuangan perusahaan \**** — menggabungkan buku besar *double-entry\* di **Supabase (PostgreSQL)**, manajemen identitas/keanggotaan/rotasi kode di **Firebase Auth & Firestore**, siaran email otomatis via **Resend**, serta **AI Auditor & 1Q Forecaster** berbasis **Gemini API\*\*.

> **Status saat ini:** Fondasi backend lengkap (Fase 1–3 core API terimplementasi, ter-wire, dan lulus `go build ./...` serta `go test -v ./internal/...`). Lihat progress terbaru di [`doc/TODO.md`](./doc/TODO.md).  
> **Pemilik / Penulis:** Faishal Candra Adilah (`icalxxz`) · **Versi Dokumen:** 1.1 (20 Desember 2026)

---

## Ringkasan Arsitektur

**Aruna** menggunakan arsitektur hibrida yang memisahkan domain identitas dari buku besar keuangan, dengan **kalkulasi deterministik di SQL/Golang** (`NUMERIC(18, 2)`, tanpa `float64`) dan **AI berpagar** sebagai auditor, penganalisis anomali, serta narator proyeksi 1 kuartal (1Q / 90 hari):

```text
[Frontend Dashboard (Web)]
   │  Authorization: Bearer <FirebaseIDToken>
   ▼
[Backend Golang API & Worker]
   ├── Firebase Admin SDK ────────────► Verifikasi ID Token & Revocation
   ├── Firestore Repository ──────────► users, companies (rotasi kode), company_members, code_rotation_logs
   ├── Resend Mailer Service ─────────► Broadcast kode rutin (7 hari) & manual anti-bocor (Idempotency-Key)
   ├── Supabase PostgreSQL (pgx/SQL) ─► Double-entry ledger, AR/AP, rekonsiliasi, aset, period_balances, audit_logs
   └── AI Pipeline (internal/ai/)
         ├── rules/<version>/ ────────► system_rules.md, policies, JSON Schema + manifest.json
         ├── Gemini Client ─────────────► Structured JSON output (timeout, retry, env tuning)
         └── verifier.go ─────────────► Validasi rule_version, data_sha256, allowlist ID & konsistensi angka
```

---

## Fitur Utama

- **Autentikasi & RBAC Berlapis** — Google Sign-In via Firebase Auth (`VerifyIDToken`), resolusi konteks `company_id`, `user_code`, `role` (`admin`, `supervisor`, `staff`), `scopes` (`sales`, `procurement`, `treasury`, `assets`), dan status keanggotaan (`pending` | `active` | `revoked`) dengan cache ber-TTL singkat (`MEMBER_CACHE_TTL_SECONDS`).
- **Rotasi Kode & Broadcast Email (Resend)** — Mengirim via Resend REST API (`https://api.resend.com/emails`) dengan `Idempotency-Key: aruna-code/<company_id>/<cycle_id>/<recipient_email>`:
  - **Rutin (`ROUTINE_CODE_ROTATION_DAYS`, default 7 hari):** dikirim ke admin + seluruh karyawan aktif; **semua pengguna termasuk admin** wajib login ulang.
  - **Manual / Anti-Bocor:** dipicu admin; **hanya karyawan** wajib login ulang, admin tidak perlu login ulang.
- **Buku Besar Double-Entry & Dual-Approval** — `draft` → `pending_review` → `posted` / `rejected` → `reversed`. Posting hanya sah jika `admin` dan `supervisor` keduanya `approved` (supervisor memiliki hak veto dengan `rejection_reason`) dan periode fiskal belum `locked`. Jurnal `posted` bersifat _immutable_ (koreksi via _reversal_).
- **AI Auditor, Anomali & 1Q Forecaster (Anti-Halusinasi)** — Menggunakan Gemini API dengan aturan berversi (`internal/ai/rules/<AI_RULES_VERSION>/`), _structured JSON output_, hashing `data_sha256`, serta verifikasi ketat di `verifier.go` sebelum disimpan ke `ai_audit_runs`, `ai_audit_findings`, atau `ai_forecast_runs` (skenario _conservative_, _base_, _optimistic_).

---

## Struktur Proyek

Target struktur modular sesuai [`doc/TRD.md`](./doc/TRD.md):

```text
.
├── cmd/
│   └── api/
│       └── main.go                  # Entry point server HTTP, wiring & graceful shutdown
├── doc/
│   ├── AFD.md                       # Architecture & Feature Document (v1.1)
│   ├── BSD.md                       # Business Specification Document (v1.1)
│   ├── PRD.md                       # Product Requirements Document (v1.1)
│   ├── TODO.md                      # Daftar progress & panduan pengetesan
│   └── TRD.md                       # Technical Requirements Document (v1.1)
├── internal/
│   ├── config/                      # env, database (pgxpool), firebase, firestore
│   ├── routes/                      # pengelompokan endpoint /api/v1 & health check
│   ├── middleware/                  # auth, cache, rbac, cors, logger
│   ├── models/                      # struct domain & response
│   ├── controllers/                 # HTTP handler & validasi request
│   ├── services/                    # auth_verifier, code_rotation (+ scheduler), email, journal, cashflow, forecast, audit
│   ├── repositories/                # query Firestore & Supabase PostgreSQL
│   ├── ai/                          # client.go, loader.go, verifier.go, rules/v1.0.0/
│   └── utils/                       # money, hash, validator
├── supabase/
│   └── migrations/                  # DDL PostgreSQL & kebijakan RLS (Supabase CLI)
├── .env.example
├── .gitignore
├── go.mod
└── go.sum
```

---

## Daftar Endpoint API (Draft v1.1)

| Method   | Endpoint                               | Role / Guard                            | Fungsi                                                                         |
| :------- | :------------------------------------- | :-------------------------------------- | :----------------------------------------------------------------------------- |
| `POST`   | `/api/v1/auth/bootstrap`               | Firebase ID Token                       | Registrasi perusahaan + profil admin awal                                      |
| `POST`   | `/api/v1/members/join`                 | Firebase ID Token                       | Ajukan masuk perusahaan (`pending`) memakai kode aktif                         |
| `POST`   | `/api/v1/members/{uid}/approve`        | `admin`                                 | Setujui user, tetapkan `role`/`scopes`, aktifkan broadcast                     |
| `DELETE` | `/api/v1/members/{uid}`                | `admin`                                 | Cabut/hapus akses user & invalidasi cache                                      |
| `POST`   | `/api/v1/codes/rotate-manual`          | `admin`                                 | Rotasi kode manual anti-bocor + broadcast Resend                               |
| `GET`    | `/api/v1/journals`                     | `admin`, `supervisor`, `staff` (scoped) | Daftar jurnal sesuai `company_id` & `scope`                                    |
| `POST`   | `/api/v1/journals`                     | `admin`, `staff` (scoped)               | Buat jurnal `draft`                                                            |
| `POST`   | `/api/v1/journals/{id}/submit`         | `admin`, `staff` (scoped)               | Ajukan jurnal ke `pending_review`                                              |
| `POST`   | `/api/v1/journals/{id}/approve`        | `admin` atau `supervisor`               | Catat keputusan dual-approval; posting jika keduanya `approved`                |
| `POST`   | `/api/v1/journals/{id}/reverse`        | `admin`                                 | Buat jurnal pembalik untuk jurnal `posted`                                     |
| `GET`    | `/api/v1/cashflow/quarterly`           | `admin`, `supervisor`                   | Hitung & ambil agregasi _cashflow_ kuartalan deterministik                     |
| `POST`   | `/api/v1/audits/run`                   | `admin`, `supervisor`                   | Jalankan audit AI berbasis _snapshot_ `data_sha256`                            |
| `GET`    | `/api/v1/audits/runs`                  | `admin`, `supervisor`                   | Riwayat _run_ audit AI per `period_id`                                         |
| `GET`    | `/api/v1/audits/runs/{run_id}`         | `admin`, `supervisor`                   | Detail _run_ audit beserta `summary_json` & temuan                             |
| `GET`    | `/api/v1/audits/findings`              | `admin`, `supervisor`                   | Filter temuan AI (`severity`, `category`, `status`)                            |
| `PATCH`  | `/api/v1/audits/findings/{finding_id}` | `admin`, `supervisor`                   | Update status temuan (`open` / `acknowledged` / `resolved` / `false_positive`) |
| `POST`   | `/api/v1/ai/chat`                      | `admin`, `supervisor`                   | Tanya-jawab _read-only_ berbasis _snapshot_ `run_id` / `period_id`             |
| `GET`    | `/api/v1/ai/status`                    | `admin`                                 | Cek provider Gemini, model aktif, `AI_RULES_VERSION` & checksum                |
| `POST`   | `/api/v1/forecasts/1q`                 | `admin`, `supervisor`                   | Simulasi deterministik 1Q + narasi Gemini terverifikasi                        |
| `GET`    | `/api/v1/forecasts/{id}`               | `admin`, `supervisor`                   | Detail proyeksi 1Q beserta label estimasi & `data_sha256`                      |

---

## Prasyarat & Cara Menjalankan

### Prasyarat

- **Go** `1.26.0` atau lebih baru
- Akun/project **Supabase** (PostgreSQL) & **Supabase CLI** (opsional untuk push migrasi)
- **Firebase** (Auth + Firestore), **Resend** (domain terverifikasi untuk produksi), dan **Gemini API** (`GEMINI_API_KEY`)

### Menjalankan Secara Lokal

1. **Clone repository**

   ```bash
   git clone <url-repo-github-kamu>
   cd GDGoC_BE
   ```

2. **Siapkan environment variable**
   Salin `.env.example` menjadi `.env`, lalu isi nilainya.
   - _Untuk prototipe `cmd/api/main.go` saat ini:_ `SUPABASE_URL` dan `SUPABASE_KEY`.
   - _Untuk arsitektur penuh (TRD v1.1):_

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
   RESEND_FROM_EMAIL=no-reply@
   CODE_PEPPER=
   ROUTINE_CODE_ROTATION_DAYS=7

   # Gemini AI Auditor & 1Q Forecaster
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

3. **Jalankan migrasi database (Supabase)**

   ```bash
   npx supabase db push --remote
   ```

4. **Install dependencies, build, test & jalankan**
   ```bash
   go mod tidy
   go build ./...
   go test -v ./internal/...
   go run ./cmd/api
   ```

> **Keamanan:** Jangan pernah meng-_commit_ file `.env`, `firebase-service-account.json`, `DATABASE_URL`, `RESEND_API_KEY`, `GEMINI_API_KEY`, atau `CODE_PEPPER` ke repository.

---

## Deploy ke Railway (via GitHub Repository)

Repository ini sudah dikonfigurasi agar siap di-deploy ke **Railway** menggunakan [`Dockerfile`](./Dockerfile) dan [`railway.toml`](./railway.toml).

### 1. Persiapan Repository GitHub

1. Pastikan seluruh perubahan terbaru (termasuk `Dockerfile`, `.dockerignore`, dan `railway.toml`) sudah di-_commit_ dan di-_push_ ke repository GitHub kamu.
2. Pastikan file sensitif (`.env` dan folder `secrets/`) **tidak ikut ter-commit** (sudah di-ignore oleh [`.gitignore`](./.gitignore)).

### 2. Buat Project & Hubungkan GitHub di Railway

1. Login ke [Railway Dashboard](https://railway.app/).
2. Klik **New Project** → pilih **Deploy from GitHub repo**.
3. Pilih repository **`GDGoC_BE`** (berikan izin akses GitHub jika diminta).
4. Railway akan otomatis mendeteksi [`railway.toml`](./railway.toml), membangun container menggunakan [`Dockerfile`](./Dockerfile) (Go 1.26 Alpine + aturan AI di `internal/ai/rules`), serta mengaktifkan _healthcheck_ pada endpoint `GET /health`.

### 3. Konfigurasi Environment Variables di Railway

Buka service backend di Railway → tab **Variables**, lalu tambahkan variabel berikut:

#### Wajib untuk Production (`APP_ENV=production`)

| Variable                    | Contoh / Keterangan                                                                                                                                                                                               |
| :-------------------------- | :---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `APP_ENV`                   | `production`                                                                                                                                                                                                      |
| `DATABASE_URL`              | Connection string PostgreSQL Supabase (`postgresql://postgres:[PASSWORD]@...sslmode=require`). Disarankan memakai **Transaction/Session Pooler URL** Supabase (IPv4 compatible) agar koneksi dari Railway stabil. |
| `FIREBASE_PROJECT_ID`       | ID project Firebase kamu                                                                                                                                                                                          |
| `FIREBASE_CREDENTIALS_JSON` | Isi lengkap file `firebase-service-account.json` (paste sebagai satu string JSON, atau dalam format _base64_). Tidak perlu mengunggah file ke repo.                                                               |
| `RESEND_API_KEY`            | API key Resend (`re_...`)                                                                                                                                                                                         |
| `RESEND_FROM_EMAIL`         | Email pengirim dari **domain terverifikasi** di Resend (contoh: `no-reply@`). _Catatan: validasi produksi menolak `onboarding@resend.dev`._                                                                       |
| `CODE_PEPPER`               | String acak panjang dan rahasia untuk hashing kode perusahaan/user                                                                                                                                                |

#### Opsional / Tuning (memiliki nilai default)

| Variable                     | Default               | Keterangan                                                            |
| :--------------------------- | :-------------------- | :-------------------------------------------------------------------- |
| `GEMINI_API_KEY`             | _(kosong)_            | API key Google Gemini untuk fitur AI Auditor, Chat, dan 1Q Forecaster |
| `AI_PROVIDER`                | `gemini`              | Provider AI aktif                                                     |
| `AI_MODEL`                   | `gemini-2.5-flash`    | Model Gemini yang digunakan                                           |
| `AI_RULES_DIR`               | `./internal/ai/rules` | Sudah ikut disalin ke dalam image Docker (`/app/internal/ai/rules`)   |
| `AI_RULES_VERSION`           | `v1.0.0`              | Versi aturan AI yang dimuat saat startup                              |
| `AI_TIMEOUT_SECONDS`         | `45`                  | Batas waktu request ke Gemini API                                     |
| `AI_MAX_RETRIES`             | `2`                   | Jumlah percobaan ulang saat request AI gagal                          |
| `FORECAST_HORIZON_DAYS`      | `90`                  | Horizon proyeksi kas 1 kuartal (hari)                                 |
| `AI_ANOMALY_RISK_THRESHOLD`  | `70`                  | Ambang skor risiko anomali (`0`–`100`)                                |
| `MEMBER_CACHE_TTL_SECONDS`   | `60`                  | TTL cache keanggotaan Firebase/Firestore                              |
| `ROUTINE_CODE_ROTATION_DAYS` | `7`                   | Interval rotasi kode rutin otomatis                                   |

> **Catatan `PORT`:** Kamu **tidak perlu** mengatur `PORT` atau `APP_PORT` secara manual. Railway otomatis menyuntikkan variabel `PORT`, dan aplikasi sudah dikonfigurasi memprioritaskan `PORT` di atas `APP_PORT`.

### 4. Generate Public Domain & Verifikasi Deploy

1. Di service Railway, buka tab **Settings** → bagian **Networking** → klik **Generate Domain** untuk mendapatkan URL publik (misalnya `https://<service-name>.up.railway.app`).
2. Tunggu status deployment menjadi **Active** (hijau), lalu verifikasi endpoint berikut:
   - `GET https://<domain-railway>/health` → memastikan `status: "ok"`, `db_connected: true`, dan `firebase_configured: true`.
   - `GET https://<domain-railway>/health/db` → memastikan koneksi live ke Supabase PostgreSQL berhasil (`database: "connected"`).
   - `GET https://<domain-railway>/api/v1/ai/status` → memastikan konfigurasi AI rules (`rules_sha256`), model, dan Resend terbaca.

---

## Rencana Rilis Bertahap

1. **Fase 1 (Fondasi):** Migrasi DDL Supabase + RLS, Firebase Auth middleware, Firestore membership & rotasi kode + broadcast Resend.
2. **Fase 2 (Ledger & Dual-Approval):** CRUD AR/AP/pembayaran, _workflow_ `draft` → `pending_review` → `posted`/`rejected`, _reversal_, dan `audit_logs`.
3. **Fase 3 (Rekonsiliasi, AI Auditor & 1Q Forecast):** Impor `bank_transactions`, `period_balances` kuartalan, `internal/ai/rules/` + `verifier.go` + integrasi Gemini API, serta endpoint `/audits/*`, `/ai/*`, dan `/forecasts/1q`.

---

## Dokumentasi

- [PRD.md](./doc/PRD.md) — Product Requirements Document (v1.1)
- [TRD.md](./doc/TRD.md) — Technical Requirements Document (v1.1)
- [BSD.md](./doc/BSD.md) — Business Specification Document (v1.1)
- [AFD.md](./doc/AFD.md) — Architecture & Feature Document (v1.1)
- [TODO.md](./doc/TODO.md) — Progress implementasi & panduan pengetesan
