# Product Requirements Document (PRD) — **aruna.org**

**Versi:** 1.1 (Updated: Modular AI Rules, Gemini API & 1Q Forecast)  
**Tanggal:** 20 Desember 2026  
**Pemilik / Penulis:** Faishal Candra Adilah (`icalxxz`)  
**Status:** Siap untuk review teknis & implementasi awal

---

## 1. Ringkasan Produk & Visi
**aruna.org** adalah platform *web dashboard* keuangan perusahaan berbasis **Golang** yang mengombinasikan buku besar *double-entry* di **Supabase (PostgreSQL)**, manajemen identitas/keanggotaan/rotasi kode di **Firebase Auth & Firestore**, siaran email otomatis via **Resend**, serta **AI Auditor & 1Q Forecaster** berbasis **Gemini API**.

Tujuan utamanya adalah menjaga **presisi angka dan kepatuhan audit** dengan pemisahan tugas yang tegas: **PostgreSQL & Golang** menjalankan seluruh kalkulasi deterministik (`NUMERIC(18, 2)`), sementara **AI** berperan sebagai pengoreksi, auditor, penganalisis anomali, dan narator proyeksi **1 kuartal (1Q / 90 hari) ke depan** tanpa pernah mengarang data atau mengubah saldo secara langsung.

---

## 2. Ruang Lingkup (In-Scope & Out-of-Scope)

### In-Scope
* Autentikasi Google Sign-In via Firebase Auth dan verifikasi ID Token di middleware Golang.
* Manajemen profil user, `user_code`, keanggotaan perusahaan, *role*, *scope*, dan rotasi kode perusahaan di Firestore.
* Broadcast email otomatis via Resend (rutin 7 hari & manual anti-bocor) dengan `Idempotency-Key`.
* Buku besar *double-entry*, sub-ledger AR/AP, alokasi pembayaran, rekonsiliasi bank, aset tetap & penyusutan, serta *snapshot* periode di Supabase Postgres.
* Alur *dual-approval* jurnal (`admin` + `supervisor` dengan hak veto supervisor) dan *immutability* jurnal `posted` (koreksi lewat *reversal*).
* Integrasi **Gemini API** dengan folder aturan modular (`internal/ai/rules/`) dan verifikasi output (`verifier.go`) untuk:
  * **Auditor & Pengoreksi:** ringkasan eksekutif, prioritas temuan, *checklist* audit, dan draf catatan koreksi jurnal.
  * **Analisis Anomali:** interpretasi pola *outlier*/lonjakan/duplikasi lintas kuartal.
  * **Prediktor 1Q ke Depan:** narasi skenario (*conservative*, *base*, *optimistic*) di atas hasil simulasi deterministik Go/SQL.
* Konfigurasi operasional & *tuning* (seperti `AI_TIMEOUT_SECONDS`, `AI_MAX_RETRIES`, `FORECAST_HORIZON_DAYS`, `ROUTINE_CODE_ROTATION_DAYS`) terpusat di `.env`.

### Out-of-Scope (Tahap Awal)
* Akuntansi lintas-database dengan *foreign key* langsung antara Firestore dan PostgreSQL.
* Penghitungan nominal uang atau saldo *cashflow* akhir oleh LLM/AI.
* Eksekusi perubahan saldo atau *posting* jurnal secara otomatis oleh AI tanpa *dual-approval* manusia.
* Integrasi *payroll* penuh atau pelaporan pajak otomatis ke sistem eksternal.

---

## 3. Persona & Hak Akses

| Peran / Scope | Fokus Operasional | Hak Akses Utama |
| :--- | :--- | :--- |
| **Admin** | Registrasi perusahaan, kelola user, rotasi kode, *lock* periode | Approval jurnal (bagian 1), *rotate* kode rutin/manual, hapus/nonaktifkan user, kelola `fiscal_periods` & `audit_logs`, jalankan & tinjau audit/forecast AI, cek `/api/v1/ai/status` |
| **Supervisor** | Pengoreksi & *checker* independen | Approval/veto jurnal (bagian 2), memberi catatan koreksi/revisi, jalankan & tinjau `ai_audit_findings` serta *forecast* 1Q |
| **Staf Penjualan (AR)** | `documents` (`sales_*`), *draft* jurnal masuk | Input/edit `draft` penjualan, pantau status piutang sesuai `scope` |
| **Staf Pembelian (AP)** | `documents` (`purchase_*`), *attachments* | Input/edit `draft` pembelian & lampiran bukti sesuai `scope` |
| **Kasir / Rekonsiliasi** | `payments`, `payment_allocations`, `bank_transactions` | Catat pembayaran & pencocokan mutasi bank |
| **Staf Aset (Opsional)** | `fixed_assets`, `depreciation_entries` | Jadwal penyusutan & penyiapan tutup buku |

---

## 4. Alur Utama Sistem

### 4.1 Registrasi Admin & Perusahaan
1. Admin login dengan Google via Firebase Auth; FE mengirim `Authorization: Bearer <idToken>` ke Golang.
2. Golang memverifikasi token (`VerifyIDToken`), membuat `company_id` di Postgres serta profil/`user_code` admin dan kode awal (rutin 7-harian & manual/darurat) di Firestore.

### 4.2 Onboarding Karyawan & Persetujuan Admin
1. Karyawan login Google Auth dan masuk antrean `pending` tanpa akses data keuangan.
2. Admin menyetujui akun, menetapkan `role` & `scope`, mendaftarkan email ke daftar siaran, lalu karyawan bergabung memakai kode perusahaan aktif.

### 4.3 Pencabutan / Penghapusan Karyawan
1. Admin menonaktifkan atau menghapus karyawan di Firestore/panel admin dan mengeluarkannya dari daftar siaran.
2. Middleware Golang menolak akses berikutnya berdasarkan status nonaktif/dicabut (tidak bergantung pada masa berlaku kode).

### 4.4 Dua Jalur Rotasi Kode & Broadcast Resend
* **Kode Rutin (Tiap 7 Hari / `ROUTINE_CODE_ROTATION_DAYS`):** *Scheduler* Golang membuat kode baru + `cycleID` unik, mengirim email satu per satu via Resend ke **admin + seluruh karyawan aktif**, dan mewajibkan **seluruh pengguna termasuk admin** login/verifikasi ulang.
* **Kode Manual / Anti-Bocor:** Dipicu admin saat ada risiko kebocoran kode; Resend menyiarkan kode baru ke penerima aktif, **admin tidak perlu login ulang**, sedangkan **seluruh karyawan** wajib login/verifikasi ulang.
* *Catatan produksi:* gunakan domain terverifikasi di Resend sebagai `From`, bukan `onboarding@resend.dev`.

### 4.5 Dual-Approval Jurnal
1. Staf membuat jurnal `draft` -> diajukan ke `pending_review`.
2. Keputusan dicatat di `journal_approvals` untuk `admin` dan `supervisor`.
3. Status berubah menjadi `posted` **hanya jika** keduanya `approved` dan periode fiskal belum `locked`. Jika `supervisor` menolak (hak veto), jurnal ditolak beserta `rejection_reason` untuk revisi.

### 4.6 Audit AI, Analisis Anomali & Prediksi 1Q (Anti-Halusinasi)
1. **Agregasi deterministik:** Backend menghitung angka *cashflow* kuartalan, daftar anomali kandidat, atau simulasi proyeksi 1Q (berbasis *opening cash*, jadwal AR/AP jatuh tempo, beban tetap/penyusutan) di PostgreSQL/Golang.
2. **Hashing & Grounding:** Backend menghitung `data_sha256` dari *snapshot* data sumber dan memuat aturan aktif dari `internal/ai/rules/<AI_RULES_VERSION>/`.
3. **Pemanggilan Gemini API:** Backend memanggil Gemini dengan *structured output* (JSON Schema ketat), `context.WithTimeout` (`AI_TIMEOUT_SECONDS`), dan *retry* terbatas (`AI_MAX_RETRIES`).
4. **Verifikasi Output (`verifier.go`):** Sebelum disimpan, backend memvalidasi kesesuaian `rule_version`, `data_sha256`, *allowlist* ID transaksi/jurnal, serta konsistensi angka ringkasan. Respons yang gagal validasi ditolak.
5. **Penyimpanan Terpisah:** Hasil audit disimpan di `ai_audit_runs` & `ai_audit_findings`; hasil proyeksi masa depan disimpan terpisah di `ai_forecast_runs` dengan label estimasi/skenario.

---

## 5. Kebutuhan Fungsional (FR)
* **FR-01 (Auth & Context):** Memvalidasi Firebase ID Token di setiap *request* API dan me-resolve `company_id`, `user_code`, `role`, `scope`, serta status aktif.
* **FR-02 (User & Code Lifecycle):** Menyediakan endpoint registrasi perusahaan, *approve/assign scope*, *revoke/delete* user, *rotate* kode manual, dan *job* rotasi 7-harian.
* **FR-03 (Email Broadcast):** Mengirim notifikasi kode lewat Resend dengan header `Idempotency-Key` berbasis siklus dan email penerima.
* **FR-04 (Ledger & Sub-Ledger):** CRUD `draft` transaksi/dokumen, *submit* `pending_review`, *dual-approval*, *posting* atomik, dan *reversal* untuk jurnal `posted`.
* **FR-05 (AI Auditor & Findings):**
  * `POST /api/v1/audits/run` — jalankan audit AI berbasis *snapshot* `data_sha256`.
  * `GET /api/v1/audits/runs` & `GET /api/v1/audits/runs/{run_id}` — riwayat & detail *run* audit.
  * `GET /api/v1/audits/findings` & `PATCH /api/v1/audits/findings/{finding_id}` — filter dan tindak lanjut temuan (`open` / `acknowledged` / `resolved` / `false_positive`).
* **FR-06 (AI Chat & Status):**
  * `POST /api/v1/ai/chat` — tanya-jawab *read-only* kontekstual atas `run_id` / `period_id` tertentu.
  * `GET /api/v1/ai/status` — informasi kesiapan provider Gemini, model aktif, `AI_RULES_VERSION`, tanpa membocorkan API key.
* **FR-07 (1Q Forecast):**
  * `POST /api/v1/forecasts/1q` — hitung simulasi 1Q (konservatif, dasar, optimistis) secara deterministik di Go/SQL lalu panggil Gemini untuk narasi skenario, risiko *cash crunch*, dan sensitivitas.
  * `GET /api/v1/forecasts/{id}` — ambil detail proyeksi 1Q beserta label estimasi & `data_sha256`.

---

## 6. Kebutuhan Non-Fungsional & Keamanan (NFR)
* **Presisi Finansial:** Seluruh nominal uang menggunakan `NUMERIC(18, 2)` di Postgres dan *integer minor unit* / *decimal* di Go (dilarang `float64`).
* **Auditability & Immutability:** Trigger Postgres memblokir mutasi pada periode `locked`, mengunci jurnal `posted` & barisnya, serta menegakkan debit = kredit saat `posted`.
* **Anti-Halusinasi AI:** `internal/ai/rules/` wajib dikelola berversi; `verifier.go` wajib menolak temuan yang memuat ID transaksi fiktif atau angka ringkasan yang menyimpang dari *snapshot* DB.
* **Isolasi Tenant & Cache:** Setiap query Postgres difilter ketat oleh `company_id` (dan RLS aktif); *cache* keanggotaan di Go memakai TTL singkat (`MEMBER_CACHE_TTL_SECONDS`) + *invalidation* saat pencabutan user.
* **Keandalan Broadcast & AI:** *Retry* dengan *backoff* untuk Resend (`Idempotency-Key`) dan panggilan Gemini API (`AI_MAX_RETRIES`, `AI_TIMEOUT_SECONDS`).
* **Manajemen Rahasia:** `DATABASE_URL`, `RESEND_API_KEY`, `GEMINI_API_KEY`, `CODE_PEPPER`, dan kredensial Firebase wajib disimpan di `.env` / *secret manager* server (tidak pernah di-*commit* ke Git atau diekspos ke *frontend*).

---

## 7. Data, Aturan AI & Konfigurasi
* **Backend:** Golang (struktur modular: `cmd/api`, `internal/config`, `internal/routes`, `internal/middleware`, `internal/models`, `internal/controllers`, `internal/services`, `internal/repositories`, `internal/ai`, `internal/utils`, `supabase/migrations/`).
* **Folder Aturan AI Modular (`internal/ai/rules/`):**
  * `manifest.json` — versi aktif, checksum/hash aturan, tanggal efektif.
  * `v1.0.0/system_rules.md` — aturan *grounding* mutlak, larangan fabrikasi, label prediksi 1Q.
  * `v1.0.0/audit_policy.json` — ambang anomali, kategori temuan, kewajiban kutip ID transaksi.
  * `v1.0.0/forecast_policy.json` — parameter skenario 1Q (*conservative*, *base*, *optimistic*).
  * `v1.0.0/response_schema.json` — JSON Schema ketat untuk *structured output* Gemini.
* **Firestore:** `users`, `companies` (metadata/rotasi kode), `company_members` (status, `role`, `scope`, email broadcast), `code_rotation_logs`.
* **Supabase Postgres:** `companies`, `fiscal_periods`, `accounts`, `parties`, `dimensions`, `tax_codes`, `fx_rates`, `journal_entries`, `journal_approvals`, `journal_lines`, `attachments`, `documents`, `document_lines`, `payments`, `payment_allocations`, `bank_accounts`, `bank_transactions`, `reconciliation_matches`, `fixed_assets`, `depreciation_entries`, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `ai_forecast_runs`, `audit_logs`.
* **Konfigurasi `.env` (ringkas):** `DATABASE_URL`, `FIREBASE_PROJECT_ID`, `FIREBASE_CREDENTIALS_FILE`, `MEMBER_CACHE_TTL_SECONDS`, `RESEND_API_KEY`, `RESEND_FROM_EMAIL`, `CODE_PEPPER`, `ROUTINE_CODE_ROTATION_DAYS`, `AI_PROVIDER=gemini`, `GEMINI_API_KEY`, `AI_MODEL=gemini-2.5-flash`, `AI_TIMEOUT_SECONDS=45`, `AI_MAX_RETRIES=2`, `AI_RULES_DIR=./internal/ai/rules`, `AI_RULES_VERSION=v1.0.0`, `FORECAST_HORIZON_DAYS=90`, `AI_ANOMALY_RISK_THRESHOLD=70`.

---

## 8. Metrik Keberhasilan & Risiko
* **KPI:** 0 jurnal `posted` tidak seimbang; 100% *run* AI Auditor & 1Q Forecast memiliki `data_sha256` dan `rule_version` valid; 0 temuan AI tersimpan dengan ID transaksi fiktif; waktu pencabutan akses mantan karyawan < 1 menit.
* **Risiko Utama:** *Drift* status user antara Firestore dan akses API (mitigasi: *lookup* server-side + *cache* pendek), *deliverability* email masuk spam (mitigasi: domain terverifikasi + SPF/DKIM/DMARC), halusinasi/error JSON dari LLM (mitigasi: *structured output* + `verifier.go`), dan *deadlock* approval (mitigasi: SLA/notifikasi ke Admin & Supervisor).

---

## 9. Rencana Rilis Bertahap (Milestone)
1. **Fase 1 (Fondasi):** Migrasi DDL Supabase + RLS, Firebase Auth middleware, Firestore membership & rotasi kode + Resend broadcast.
2. **Fase 2 (Ledger & Dual-Approval):** CRUD AR/AP/pembayaran, *workflow* `draft` -> `pending_review` -> `posted`/`rejected`, *reversal*, dan `audit_logs`.
3. **Fase 3 (Rekonsiliasi & AI Auditor + 1Q Forecast):** Impor `bank_transactions`, `period_balances` kuartalan, setup `internal/ai/rules/` + `verifier.go` + integrasi Gemini API, endpoint `/audits/*`, `/ai/*`, dan `/forecasts/1q`.