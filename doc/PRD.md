# Product Requirements Document (PRD) — **aruna.org**

**Versi:** 1.0 (Draft Arsitektur)  
**Tanggal:** 20 Desember 2026  
**Pemilik / Penulis:** Faishal Candra Adilah (`icalxxz`)  
**Status:** Siap untuk review teknis & implementasi awal

---

## 1. Ringkasan Produk & Visi
**aruna.org** adalah platform *web dashboard* keuangan perusahaan berbasis **Golang** yang mengombinasikan buku besar *double-entry* di **Supabase (PostgreSQL)**, manajemen identitas/keanggotaan/rotasi kode di **Firebase Auth & Firestore**, siaran email otomatis via **Resend**, serta **AI Auditor** untuk meninjau *cashflow* kuartalan, mendeteksi anomali, dan menyiapkan *checklist* audit.

Tujuan utamanya adalah menjaga **presisi angka dan kepatuhan audit** (kalkulasi deterministik di SQL/Go, bukan di LLM) sekaligus memberi kontrol akses berlapis dan *dual-approval* sebelum jurnal dikunci sebagai `posted`.

---

## 2. Ruang Lingkup (In-Scope & Out-of-Scope)

### In-Scope
* Autentikasi Google Sign-In via Firebase Auth dan verifikasi ID Token di middleware Golang.
* Manajemen profil user, `user_code`, keanggotaan perusahaan, *role*, *scope*, dan rotasi kode perusahaan di Firestore.
* Broadcast email otomatis via Resend (rutin 7 hari & manual anti-bocor) dengan `Idempotency-Key`.
* Buku besar *double-entry*, sub-ledger AR/AP, alokasi pembayaran, rekonsiliasi bank, aset tetap & penyusutan, serta *snapshot* periode di Supabase Postgres.
* Alur *dual-approval* jurnal (`admin` + `supervisor` dengan hak veto supervisor) dan *immutability* jurnal `posted` (koreksi lewat *reversal*).
* AI Auditor berbasis *snapshot* terverifikasi per kuartal (`ai_audit_runs` & `ai_audit_findings`).

### Out-of-Scope (Tahap Awal)
* Akuntansi lintas-database dengan *foreign key* langsung antara Firestore dan PostgreSQL.
* Penghitungan nominal uang atau saldo *cashflow* akhir oleh LLM.
* Integrasi *payroll* penuh atau pelaporan pajak otomatis ke sistem eksternal.

---

## 3. Persona & Hak Akses

| Peran / Scope | Fokus Operasional | Hak Akses Utama |
| :--- | :--- | :--- |
| **Admin** | Registrasi perusahaan, kelola user, rotasi kode, *lock* periode | Approval jurnal (bagian 1), *rotate* kode rutin/manual, hapus/nonaktifkan user, kelola `fiscal_periods` & `audit_logs` |
| **Supervisor** | Pengoreksi & *checker* independen | Approval/veto jurnal (bagian 2), memberi catatan koreksi/revisi, review temuan AI Auditor |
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
* **Kode Rutin (Tiap 7 Hari):** *Scheduler* Golang membuat kode baru + `cycleID` unik, mengirim email satu per satu via Resend ke **admin + seluruh karyawan aktif**, dan mewajibkan **seluruh pengguna termasuk admin** login/verifikasi ulang.
* **Kode Manual / Anti-Bocor:** Dipicu admin saat ada risiko kebocoran kode; Resend menyiarkan kode baru ke penerima aktif, **admin tidak perlu login ulang**, sedangkan **seluruh karyawan** wajib login/verifikasi ulang.
* *Catatan produksi:* gunakan domain terverifikasi di Resend sebagai `From`, bukan `onboarding@resend.dev`.

### 4.5 Dual-Approval Jurnal
1. Staf membuat jurnal `draft` -> diajukan ke `pending_review`.
2. Keputusan dicatat di `journal_approvals` untuk `admin` dan `supervisor`.
3. Status berubah menjadi `posted` **hanya jika** keduanya `approved` dan periode fiskal belum `locked`. Jika `supervisor` menolak (hak veto), jurnal ditolak beserta `rejection_reason` untuk revisi.

---

## 5. Kebutuhan Fungsional (FR)
* **FR-01 (Auth & Context):** Memvalidasi Firebase ID Token di setiap *request* API dan me-resolve `company_id`, `user_code`, `role`, `scope`, serta status aktif.
* **FR-02 (User & Code Lifecycle):** Menyediakan endpoint registrasi perusahaan, *approve/assign scope*, *revoke/delete* user, *rotate* kode manual, dan *job* rotasi 7-harian.
* **FR-03 (Email Broadcast):** Mengirim notifikasi kode lewat Resend dengan header `Idempotency-Key` berbasis siklus dan email penerima.
* **FR-04 (Ledger & Sub-Ledger):** CRUD `draft` transaksi/dokumen, *submit* `pending_review`, *dual-approval*, *posting* atomik, dan *reversal* untuk jurnal `posted`.
* **FR-05 (Cashflow & AI Auditor):** Menghitung *cashflow* kuartalan secara deterministik di SQL/Go, menghasilkan `data_sha256`, memanggil LLM dengan *structured output*, lalu menyimpan hasil ke `ai_audit_runs` & `ai_audit_findings`.

---

## 6. Kebutuhan Non-Fungsional & Keamanan (NFR)
* **Presisi Finansial:** Seluruh nominal uang menggunakan `NUMERIC(18, 2)` di Postgres dan *integer minor unit* / *decimal* di Go (dilarang `float64`).
* **Auditability & Immutability:** Trigger Postgres memblokir mutasi pada periode `locked`, mengunci jurnal `posted` & barisnya, serta menegakkan debit = kredit saat `posted`.
* **Isolasi Tenant & Cache:** Setiap query Postgres difilter ketat oleh `company_id` (dan RLS aktif); *cache* keanggotaan di Go memakai TTL singkat + *invalidation* saat pencabutan user.
* **Keandalan Broadcast:** *Retry* dengan *backoff* serta pencatatan status kirim per penerima agar terhindar dari duplikasi.

---

## 7. Data & Arsitektur Teknis
* **Backend:** Golang (struktur modular: `cmd`, `internal/config`, `routes`, `middleware`, `models`, `controllers`, `services`, `repositories`, `utils`, `migrations`).
* **Firestore:** `users`, `companies` (metadata/rotasi kode), `company_members` (status, `role`, `scope`, email broadcast).
* **Supabase Postgres:** DDL *double-entry* terupdate (`companies`, `fiscal_periods`, `accounts`, `parties`, `dimensions`, `tax_codes`, `fx_rates`, `journal_entries`, `journal_approvals`, `journal_lines`, `attachments`, `documents`, `document_lines`, `payments`, `payment_allocations`, `bank_accounts`, `bank_transactions`, `reconciliation_matches`, `fixed_assets`, `depreciation_entries`, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `audit_logs`).

---

## 8. Metrik Keberhasilan & Risiko
* **KPI:** 0 jurnal `posted` tidak seimbang; 100% *run* AI Auditor memiliki `data_sha256` valid; waktu pencabutan akses mantan karyawan < 1 menit (dengan *cache* pendek/revokasi).
* **Risiko Utama:** *Drift* status user antara Firestore dan akses API (mitigasi: *lookup* server-side + *cache* pendek), *deliverability* email masuk spam (mitigasi: domain terverifikasi + SPF/DKIM/DMARC), dan *deadlock* approval (mitigasi: SLA/notifikasi ke Admin & Supervisor).

---

## 9. Rencana Rilis Bertahap (Milestone)
1. **Fase 1 (Fondasi):** Migrasi DDL Supabase + RLS, Firebase Auth middleware, Firestore membership & rotasi kode + Resend broadcast.
2. **Fase 2 (Ledger & Dual-Approval):** CRUD AR/AP/pembayaran, *workflow* `draft` -> `pending_review` -> `posted`/`rejected`, *reversal*, dan `audit_logs`.
3. **Fase 3 (Rekonsiliasi & AI Auditor):** Impor `bank_transactions`, `period_balances` kuartalan, integrasi LLM *structured output*, dan panel review temuan.