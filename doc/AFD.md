# Architecture & Feature Document (AFD) — **aruna.org**

**Versi:** 1.0  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Tujuan Dokumen
Dokumen ini merangkum **arsitektur sistem** dan **spesifikasi fitur** untuk **aruna.org** sebagai jembatan antara keputusan bisnis (BSD), kebutuhan produk (PRD), dan rancangan teknis (TRD).

---

## 2. Gambaran Arsitektur (Hybrid Split)
**aruna.org** memisahkan domain identitas/akses dari domain buku besar keuangan agar tidak terjadi *foreign key* lintas database maupun *drift* presisi angka:

```text
[Frontend Dashboard (Web)]
   │  Authorization: Bearer <FirebaseIDToken>
   ▼
[Backend Golang API & Worker]
   ├── Firebase Admin SDK ────────────► Verifikasi ID Token & Revocation
   ├── Firestore Repository ──────────► users, companies (rotasi kode), company_members
   ├── Resend Mailer Service ─────────► Broadcast kode rutin (7 hari) & manual anti-bocor
   ├── Supabase PostgreSQL (pgx/SQL) ─► Double-entry ledger, AR/AP, rekonsiliasi, aset, audit_logs
   └── AI Client (Structured JSON) ───► Narasi, anomali, checklist atas snapshot terverifikasi
```

---

## 3. Komponen Arsitektur & Batas Tanggung Jawab

| Komponen | Teknologi | Tanggung Jawab Utama | Batasan / Larangan |
| :--- | :--- | :--- | :--- |
| **API & Scheduler** | Golang (Go) | Validasi token, RBAC/scope, *dual-approval* atomik, *cron* 7-harian, *trigger* rotasi manual | Jangan hitung uang dengan `float64` |
| **Identitas & Keanggotaan** | Firebase Auth + Firestore | Google Sign-In, profil, `user_code`, `company_members`, *hash* kode rutin & manual | Bukan sumber kebenaran saldo/jurnal |
| **Ledger & Audit DB** | Supabase PostgreSQL | `NUMERIC(18, 2)`, *composite FK*, *trigger* lock/immutability, `period_balances`, `audit_logs` | Jangan buat relasi FK langsung ke Firestore |
| **Email Broadcast** | Resend (`resend-go/v4`) | Kirim notifikasi kode satu per satu dengan `Idempotency-Key` | Jangan pakai `onboarding@resend.dev` di produksi |
| **AI Auditor** | LLM API (*Structured JSON*) | Ringkasan *cashflow* kuartalan, deteksi anomali, *checklist* audit berbasis `data_sha256` | Dilarang mengarang atau mengubah angka saldo |

---

## 4. Katalog Fitur & Alur Kerja

### F-01: Autentikasi & Resolusi Konteks Pengguna
* FE mengirim Firebase ID Token ke middleware Golang.
* Golang memverifikasi token dan me-resolve `company_id`, `user_code`, `role`, `scopes`, serta `status` (`pending` | `active` | `revoked`).
* Cache keanggotaan memakai TTL singkat (<= 60 detik) dan di-*invalidate* saat perubahan status oleh Admin.

### F-02: Onboarding, Persetujuan & Pencabutan Karyawan
* User baru masuk ke antrean `pending` setelah Google Sign-In.
* Admin menyetujui, menetapkan `role` (`admin` | `supervisor` | `staff`) dan `scopes` (`sales`, `procurement`, `treasury`, `assets`), lalu mendaftarkan email ke daftar siaran.
* Saat Admin menghapus/menonaktifkan karyawan, akses API langsung ditolak (`403`) dan email dikeluarkan dari siaran.

### F-03: Rotasi Kode Perusahaan & Broadcast Resend
* **Jalur Rutin (7 Hari):** *Scheduler* membuat `cycle_id` & kode baru, mengirim email ke **Admin + seluruh karyawan `active`**, dan mewajibkan **seluruh pengguna termasuk Admin** login/verifikasi ulang.
* **Jalur Manual (Anti-Bocor):** Dipicu Admin via endpoint rotasi manual; membuat `cycle_id` & kode baru, menyiarkan ke penerima aktif, **Admin tidak perlu login ulang**, sedangkan **seluruh karyawan** wajib login/verifikasi ulang.

### F-04: Buku Besar, Sub-Ledger & Rekonsiliasi
* Mendukung `journal_entries`, `journal_lines`, `documents` (AR/AP), `payments`, `payment_allocations`, `bank_transactions`, `reconciliation_matches`, serta `fixed_assets` & `depreciation_entries`.
* Seluruh relasi lintas tabel finansial memakai *composite foreign key* `(id, company_id)` untuk mencegah kebocoran *tenant*.

### F-05: Dual-Approval & Immutability Jurnal
* Alur status: `draft` -> `pending_review` -> `posted` / `rejected` -> `reversed`.
* Posting hanya sah jika **Admin** dan **Supervisor** keduanya `approved` dalam transaksi DB serta `fiscal_periods.status <> 'locked'`.
* Hak veto Supervisor menolak jurnal beserta `rejection_reason`; koreksi jurnal `posted` wajib memakai *reversal entry*.

### F-06: Cashflow Kuartalan & AI Auditor
* Agregasi *cashflow* kuartalan dihitung secara deterministik di SQL/Go lalu di-*hash* (`data_sha256`).
* Hasil *run* dan temuan tersimpan di `ai_audit_runs` serta `ai_audit_findings` dengan status review (`open`, `acknowledged`, `resolved`, `false_positive`).

---

## 5. Struktur Folder Backend (Go)
* `cmd/api/main.go` — *bootstrap* konfigurasi, koneksi DB/Firestore, *scheduler*, dan server HTTP.
* `internal/config/` — `env.go`, `database.go`, `firebase.go`, `firestore.go`.
* `internal/middleware/` — `auth.go`, `rbac.go`, `cors.go`, `logger.go`.
* `internal/routes/` — pengelompokan endpoint `/api/v1`.
* `internal/models/` — struct request/response, *member*, *journal*, *cashflow*, *audit*.
* `internal/controllers/` — validasi HTTP & pemetaan JSON.
* `internal/services/` — *member*, *code_rotation*, *email* (Resend), *journal*, *cashflow*, *audit*, *ai_client*.
* `internal/repositories/` — *query* Firestore & Supabase PostgreSQL.
* `internal/utils/` — `money.go`, `hash.go`, `validator.go`.
* `migrations/` — migrasi DDL PostgreSQL & kebijakan RLS Supabase.

---

## 6. Keputusan Desain & Mitigasi Risiko
* **Drift status Firestore vs API:** Mitigasi dengan *lookup* server-side, TTL *cache* pendek, dan *invalidation* eksplisit saat `revoke`/`delete`.
* **Duplikasi broadcast email:** Mitigasi dengan `Idempotency-Key` berbasis `company_id`, `cycle_id`, dan email penerima.
* **Manipulasi pasca-posting:** Mitigasi dengan *trigger* `fn_guard_journal_period`, `fn_guard_posted_journal_mutation`, `fn_guard_posted_journal_lines`, dan `trg_check_journal_balanced`.