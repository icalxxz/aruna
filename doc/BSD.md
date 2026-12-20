# Business Specification Document (BSD) — **aruna.org**

**Versi:** 1.1 (Synced with PRD v1.1 & AFD v1.1: Gemini API, Modular AI Rules, 1Q Forecast)  
**Tanggal:** 20 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Tujuan Bisnis & Ruang Lingkup
**aruna.org** menyediakan *backend* dan *dashboard* pengelolaan keuangan perusahaan yang mengombinasikan pencatatan buku besar *double-entry*, kontrol persetujuan ganda (*dual-approval*), rotasi kode akses berkala, siaran email otomatis, serta **AI Auditor & 1Q Forecaster** berbasis **Gemini API**.

Keputusan bisnis utama yang dikunci pada dokumen ini:
* **Sumber kebenaran keuangan:** Supabase (PostgreSQL) menampung seluruh data transaksi, jurnal, dokumen AR/AP, pembayaran, rekonsiliasi bank, aset tetap, *snapshot* periode, temuan AI Auditor, proyeksi 1Q (`ai_forecast_runs`), dan *audit log*.
* **Identitas & keanggotaan:** Firebase Authentication (Google Sign-In) untuk autentikasi, dan Firestore untuk profil pengguna, `user_code`, keanggotaan perusahaan (`company_members`), *role*, *scope*, serta rotasi kode perusahaan.
* **Siaran email:** Resend (`github.com/resend/resend-go/v4`) dengan `Idempotency-Key` per siklus dan penerima.
* **Kalkulasi deterministik & AI berpagar:** Seluruh perhitungan nominal, arus kas kuartalan, dan simulasi dasar 1Q (90 hari) dihitung di SQL/Golang (`NUMERIC(18, 2)`). **Gemini API** digunakan sebagai pengoreksi, auditor, penganalisis anomali, dan narator skenario 1Q dengan aturan berversi di `internal/ai/rules/`, *tuning* operasional di `.env`, serta verifikasi ketat (`verifier.go`) agar tidak mengarang data.

---

## 2. Struktur Organisasi, Peran & Hak Akses

| Peran / Scope | Tanggung Jawab Bisnis | Izin Operasional |
| :--- | :--- | :--- |
| **Admin** | Registrasi perusahaan, tata kelola akses, rotasi kode, tutup periode | Buat perusahaan, *approve/revoke/delete* user, *rotate* kode rutin/manual, *approval* jurnal (sisi 1), *lock* `fiscal_periods`, akses `audit_logs`, jalankan audit/forecast AI & cek `/api/v1/ai/status` |
| **Supervisor** | Pengawasan & koreksi independen | *Approval* atau veto jurnal (sisi 2), isi alasan penolakan/revisi, tinjau `ai_audit_findings` & proyeksi 1Q |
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
2. Status pencabutan harus langsung memblokir akses di *middleware* Golang (dengan *cache* ber-TTL singkat `MEMBER_CACHE_TTL_SECONDS` / *invalidation*), bukan menunggu masa berlaku kode habis.

### 3.4 Kebijakan Rotasi Kode & Broadcast Email (Resend)
| Jalur Kode | Pemicu | Penerima Email | Kebijakan Re-Login |
| :--- | :--- | :--- | :--- |
| **Kode Rutin (`ROUTINE_CODE_ROTATION_DAYS`)** | *Scheduler* / *cron* (default 7 hari, `cycleID` unik) | Admin + seluruh karyawan aktif | **Seluruh pengguna termasuk Admin** wajib login/verifikasi ulang |
| **Kode Manual / Anti-Bocor** | Trigger manual Admin (antisipasi kebocoran kode) | Penerima aktif (karyawan & notifikasi sesuai aturan) | **Karyawan** wajib login/verifikasi ulang; **Admin tidak perlu login ulang** |

* Pengiriman dilakukan satu per satu (bukan BCC massal) memakai header `Idempotency-Key`.
* Produksi wajib menggunakan domain terverifikasi di Resend sebagai pengirim (`From`), bukan `onboarding@resend.dev`.

### 3.5 Dual-Approval & Immutability Jurnal
1. Transaksi masuk sebagai `draft` -> diajukan ke `pending_review`.
2. Keputusan dicatat di `journal_approvals` untuk `admin` dan `supervisor`.
3. Jurnal berubah menjadi `posted` **hanya jika** keduanya `approved` dan `fiscal_periods.status <> 'locked'`.
4. Jika **Supervisor menolak** (hak veto), jurnal ditolak beserta `rejection_reason` untuk revisi.
5. Jurnal `posted` dan barisnya bersifat *immutable*; koreksi wajib memakai *reversal entry*.

### 3.6 Tata Kelola Audit AI, Anomali & Proyeksi 1Q
1. Simulasi dasar *cashflow* kuartalan dan skenario 1Q (*conservative*, *base*, *optimistic*) dihitung deterministik di SQL/Golang.
2. Aturan kebijakan, ambang anomali, dan *JSON Schema* disimpan terpisah di folder `internal/ai/rules/<AI_RULES_VERSION>/` agar mudah diperbarui tanpa mengubah logika inti.
3. Parameter operasional (*timeout*, *retry*, model, *horizon* 90 hari, TTL *cache*) dikontrol lewat `.env`.
4. Setiap *run* AI wajib melalui `verifier.go` sebelum disimpan ke `ai_audit_runs` & `ai_audit_findings` (audit) atau `ai_forecast_runs` (prediksi 1Q), dan proyeksi 1Q wajib dilabeli estimasi/skenario.

---

## 4. Aturan Integritas Data & Keuangan
* **Mata uang & presisi:** Gunakan `NUMERIC(18, 2)` di Postgres dan *integer minor unit* / *decimal* di Golang; dilarang menggunakan `float64` untuk nominal uang.
* **Keseimbangan buku besar:** Jurnal `posted` wajib memiliki minimal 2 baris dan total debit sama dengan total kredit.
* **Isolasi *tenant*:** Setiap *query* Postgres difilter per `company_id` (dengan RLS aktif di Supabase) dan memakai *composite foreign key* lintas tabel finansial.
* **Jejak audit AI:** Setiap *run* menyimpan `period_id`, `data_sha256`, `rule_version`, `model_name`, `prompt_version`, dan temuan terstruktur.

---

## 5. Kontrak Integrasi & Struktur Proyek
* **Struktur modular Golang:** `cmd/api`, `internal/config`, `internal/routes`, `internal/middleware`, `internal/models`, `internal/controllers`, `internal/services`, `internal/repositories`, `internal/ai` (termasuk `rules/` & `verifier.go`), `internal/utils`, serta `supabase/migrations/`.
* **Koleksi Firestore:** `users`, `companies` (metadata & rotasi kode), `company_members` (`user_code`, `role`, `scope`, `status`, email broadcast), `code_rotation_logs`.
* **Skema Supabase Postgres:** Tabel *ledger* & sub-ledger terupdate + `period_balances`, `ai_audit_runs`, `ai_audit_findings`, `ai_forecast_runs`, `audit_logs`.

---

## 6. Kriteria Penerimaan (Acceptance Criteria)
* *Request* tanpa Firebase ID Token yang valid atau dengan status keanggotaan nonaktif/terhapus ditolak (`401`/`403`).
* *Job* rotasi rutin dan rotasi manual tidak mengirim email duplikat saat terjadi *retry* (`Idempotency-Key` aktif).
* Jurnal tidak dapat berstatus `posted` bila salah satu dari `admin` atau `supervisor` berstatus `rejected` atau belum `approved`, maupun bila periode `locked`.
* Setiap laporan *cashflow* kuartalan dan proyeksi 1Q yang diproses AI memiliki `data_sha256` & `rule_version` yang cocok dengan *snapshot* data sumber serta lolos `verifier.go`.