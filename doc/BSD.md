# Business Specification Document (BSD) — **aruna.org**

**Versi:** 1.0  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Tujuan Bisnis & Ruang Lingkup
**aruna.org** menyediakan *backend* dan *dashboard* pengelolaan keuangan perusahaan yang mengombinasikan pencatatan buku besar *double-entry*, kontrol persetujuan ganda (*dual-approval*), rotasi kode akses berkala, siaran email otomatis, serta **AI Auditor** untuk evaluasi *cashflow* kuartalan.

Keputusan bisnis utama yang dikunci pada dokumen ini:
* **Sumber kebenaran keuangan:** Supabase (PostgreSQL) menampung seluruh data transaksi, jurnal, dokumen AR/AP, pembayaran, rekonsiliasi bank, aset tetap, *snapshot* periode, temuan AI Auditor, dan *audit log*.
* **Identitas & keanggotaan:** Firebase Authentication (Google Sign-In) untuk autentikasi, dan Firestore untuk profil pengguna, `user_code`, keanggotaan perusahaan (`company_members`), *role*, *scope*, serta rotasi kode perusahaan.
* **Siaran email:** Resend (`github.com/resend/resend-go/v4`) dengan `Idempotency-Key` per siklus dan penerima.
* **Kalkulasi deterministik:** Angka *cashflow* kuartalan dihitung di SQL/Golang (bukan oleh LLM); AI Auditor fokus pada narasi, anomali, dan *checklist* audit berbasis *snapshot* terverifikasi.

---

## 2. Struktur Organisasi, Peran & Hak Akses

| Peran / Scope | Tanggung Jawab Bisnis | Izin Operasional |
| :--- | :--- | :--- |
| **Admin** | Registrasi perusahaan, tata kelola akses, rotasi kode, tutup periode | Buat perusahaan, *approve/revoke/delete* user, *rotate* kode rutin/manual, *approval* jurnal (sisi 1), *lock* `fiscal_periods`, akses `audit_logs` |
| **Supervisor** | Pengawasan & koreksi independen | *Approval* atau veto jurnal (sisi 2), isi alasan penolakan/revisi, tinjau `ai_audit_findings` |
| **Staf Penjualan (AR)** | Piutang & tagihan pelanggan | Kelola `draft` `documents` (`sales_*`) dan data pelanggan sesuai `scope` |
| **Staf Pembelian (AP)** | Utang & tagihan pemasok | Kelola `draft` `documents` (`purchase_*`) dan lampiran bukti sesuai `scope` |
| **Kasir / Rekonsiliasi** | Arus kas masuk/keluar & mutasi bank | Catat `payments`, `payment_allocations`, dan pencocokan `bank_transactions` |
| **Staf Aset (Opsional)** | Aset tetap & penyusutan | Kelola `fixed_assets` dan jadwal `depreciation_entries` |

Perkiraan komposisi tim operasional awal: **4–7 orang** (1 Admin, 1 Supervisor khusus, dan 2–5 staf AR/AP/kasir/aset).

---

## 3. Aturan Proses Bisnis

### 3.1 Registrasi Perusahaan & Admin
1. Admin masuk lewat Google Sign-In (Firebase Auth); *frontend* mengirim `Authorization: Bearer <idToken>` ke *backend* Golang.
2. Golang memverifikasi token (`VerifyIDToken`), membuat `company_id` di Supabase Postgres, serta membuat profil/`user_code` admin dan kode awal (rutin 7-harian & manual/darurat) di Firestore.

### 3.2 Onboarding & Persetujuan Karyawan
1. Karyawan masuk lewat Google Sign-In dan berstatus `pending` (tidak memiliki akses ke data keuangan).
2. Admin menyetujui akun, menetapkan `role` serta `scope` (`sales`, `procurement`, `treasury`, `assets`), mendaftarkan email ke daftar siaran, dan memvalidasi kode perusahaan aktif saat bergabung.

### 3.3 Pencabutan / Penghapusan Karyawan
1. Admin dapat menonaktifkan atau menghapus karyawan yang keluar/resign dari keanggotaan perusahaan dan daftar siaran.
2. Status pencabutan harus langsung memblokir akses di *middleware* Golang (dengan *cache* ber-TTL singkat / *invalidation*), bukan menunggu masa berlaku kode habis.

### 3.4 Kebijakan Rotasi Kode & Broadcast Email (Resend)
| Jalur Kode | Pemicu | Penerima Email | Kebijakan Re-Login |
| :--- | :--- | :--- | :--- |
| **Kode Rutin (7 Hari)** | *Scheduler* / *cron* tiap 7 hari (`cycleID` unik) | Admin + seluruh karyawan aktif | **Seluruh pengguna termasuk Admin** wajib login/verifikasi ulang |
| **Kode Manual / Anti-Bocor** | Trigger manual Admin (antisipasi kebocoran kode) | Penerima aktif (karyawan & notifikasi sesuai aturan) | **Karyawan** wajib login/verifikasi ulang; **Admin tidak perlu login ulang** |

* Pengiriman dilakukan satu per satu (bukan BCC massal) memakai header `Idempotency-Key`.
* Produksi wajib menggunakan domain terverifikasi di Resend sebagai pengirim (`From`), bukan `onboarding@resend.dev`.

### 3.5 Dual-Approval & Immutability Jurnal
1. Transaksi masuk sebagai `draft` $\rightarrow$ diajukan ke `pending_review`.
2. Keputusan dicatat di `journal_approvals` untuk `admin` dan `supervisor`.
3. Jurnal berubah menjadi `posted` **hanya jika** keduanya `approved` dan `fiscal_periods.status <> 'locked'`.
4. Jika **Supervisor menolak** (hak veto), jurnal ditolak beserta `rejection_reason` untuk revisi.
5. Jurnal `posted` dan barisnya bersifat *immutable*; koreksi wajib memakai *reversal entry*.

---

## 4. Aturan Integritas Data & Keuangan
* **Mata uang & presisi:** Gunakan `NUMERIC(18, 2)` di Postgres dan *integer minor unit* / *decimal* di Golang; dilarang menggunakan `float64` untuk nominal uang.
* **Keseimbangan buku besar:** Jurnal `posted` wajib memiliki minimal 2 baris dan total debit sama dengan total kredit.
* **Isolasi *tenant*:** Setiap *query* Postgres difilter per `company_id` (dengan RLS aktif di Supabase) dan memakai *composite foreign key* lintas tabel finansial.
* **Jejak audit AI:** Setiap *run* AI Auditor menyimpan `period_id`, `data_sha256`, `model_name`, `prompt_version`, `summary_json`, dan temuan terstruktur di `ai_audit_runs` serta `ai_audit_findings`.

---

## 5. Kontrak Integrasi & Struktur Proyek
* **Struktur modular Golang:** `cmd/api`, `internal/config`, `internal/routes`, `internal/middleware`, `internal/models`, `internal/controllers`, `internal/services`, `internal/repositories`, `internal/utils`, `migrations/`.
* **Koleksi Firestore (konseptual):** `users`, `companies` (metadata & rotasi kode), `company_members` (`user_code`, `role`, `scope`, `status`, email broadcast).
* **Skema Supabase Postgres:** `companies`, `fiscal_periods`, `accounts`, `parties`, `dimensions`, `tax_codes`, `fx_rates`, `journal_entries`, `journal_approvals`, `journal_lines`, `attachments`, `documents`, `document_lines`, `payments`, `payment_allocations`, `bank_accounts`, `bank_transactions`, `reconciliation_matches`, `fixed_assets`, `depreciation_entries`, `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `audit_logs`.

---

## 6. Kriteria Penerimaan (Acceptance Criteria)
* *Request* tanpa Firebase ID Token yang valid atau dengan status keanggotaan nonaktif/terhapus ditolak (`401`/`403`).
* *Job* rotasi 7-harian dan rotasi manual tidak mengirim email duplikat saat terjadi *retry* (`Idempotency-Key` aktif).
* Jurnal tidak dapat berstatus `posted` bila salah satu dari `admin` atau `supervisor` berstatus `rejected` atau belum `approved`, maupun bila periode `locked`.
* Setiap laporan *cashflow* kuartalan yang diaudit AI memiliki `data_sha256` yang cocok dengan *snapshot* data sumber.