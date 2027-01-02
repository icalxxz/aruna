# Product Requirements Document (PRD) — **Aruna**

**Versi:** 2.0 (Enterprise Expansion: Operating Modes, 12 SaaS Divisions, Delegated RBAC, Mode-Aware AI Financial Tracer & Executive Dashboard)  
**Tanggal:** 25 Desember 2026  
**Pemilik / Penulis:** Faishal Candra Adilah (`icalxxz`)  
**Blueprint Referensi:** [`A.1.0.0.0.md`](file:///D:/aruna/GDGoC_BE/doc/A.1.0.0.0.md)  
**Status:** Disetujui untuk implementasi bertahap (Phase 2 selesai; lanjut Phase 3 DB Migrations)

---

## 1. Ringkasan Produk & Visi

**Aruna** adalah platform _web dashboard_ keuangan dan audit perusahaan berbasis **Golang**, **Supabase (PostgreSQL)**, **Firebase Auth & Firestore**, **Resend (`arunaid.web.id`)**, dan **Gemini API**. Versi 2.0 memperluas fondasi _double-entry ledger_ menjadi sistem **SaaS keuangan & audit kuartalan yang skalabel** untuk segmen **UMKM (`lean`) → Growth (`growth`) → Enterprise (`enterprise`)**, selaras dengan prinsip akuntansi akrual (`Assets = Liabilities + Equity`, Laporan Laba Rugi, Neraca, Arus Kas, Rasio, DuPont, QoQ/YoY).

Prinsip inti tetap dipertahankan: **PostgreSQL & Golang** menjalankan seluruh kalkulasi deterministik (`NUMERIC(18, 2)` / _integer minor unit_, dilarang `float64`), sementara **Gemini AI Financial Tracer** berperan sebagai penelusur end-to-end, pendeteksi anomali, dan pengusul koreksi (_human-in-the-loop_) tanpa pernah memutasi saldo akhir secara diam-diam.

### Catatan Cakupan Ditunda (Deferred)

- Billing, _subscription_, _plan_, dan integrasi _payment gateway_/QRIS **belum diimplementasikan**.
- Namun, field `operating_mode` dirancang bersih agar tabel `plans`/`subscriptions` di masa depan dapat menempel tanpa me-refactor buku besar maupun RBAC.

---

## 2. Tiga Kelompok Operasional Utama (Pemetaan UI & Alur Kerja)

1. **Kelompok 1 — Saldo Awal (`opening_balance`)**
   - Mendukung _roll-forward_ dari _snapshot_ periode terkunci (`LOCKED`) sebelumnya serta _sub-ledger_ awal terperinci: Kas/Bank & _in-transit_, Piutang/Utang (AR/AP) faktur terbuka, Persediaan per SKU/gudang, Aset Tetap + masa manfaat & akumulasi penyusutan, Beban Gaji Akrual (_accrued payroll_), Pajak, dan Ekuitas/Modal.
2. **Kelompok 2 — Audit Transaksi per Periode (`period_audit`)**
   - _Sub-ledger_ operasional terpisah dari jurnal manual: AR (_Order-to-Cash_), AP (_Procure-to-Pay_), Persediaan/COGS, Treasury/Rekonsiliasi Bank, Payroll/Akrual/Penyusutan, dan penyesuaian Pajak.
   - Alur **Maker → Checker → Dual Approval** (`admin` + `supervisor` / `internal_control`) sebelum _posting_ ke buku besar (ditegakkan sesuai `operating_mode` aktif untuk periode `OPEN`).
3. **Kelompok 3 — Audit Hasil Akhir (`final_audit`)**
   - _Close checklist_ per divisi, Laporan Laba Rugi (_Income Statement_), Neraca (_Balance Sheet_), Arus Kas (_Cash Flow_ langsung/tidak langsung), Perubahan Ekuitas, Rasio (Likuiditas, Leverage, Aktivitas, Profitabilitas, DuPont), perbandingan QoQ/YoY, temuan AI Tracer, Jejak Audit (_Audit Trail_), dan Penguncian Periode Final (_Final Period Lock_).

---

## 3. Mode Operasi Tenant (`operating_mode`) & Onboarding

Satu skema DB dan RBAC terpadu melayani seluruh skala bisnis. Kompleksitas UI dan ketatnya alur kerja menyesuaikan konfigurasi tenant (tanpa verifikasi dokumen legal saat pendaftaran):

| Mode             | Target   | Modul & Kontrol Aktif                                                                                                                                                                        | Aturan AI Kustom                                                                                                                 |
| :--------------- | :------- | :------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | :------------------------------------------------------------------------------------------------------------------------------- |
| **`lean`**       | UMKM     | Modul inti (Kas/Bank, Penjualan/AR, Pembelian/AP, GL dasar), persetujuan _owner_ sederhana, UI ringan, dan **Role Preset Templates** siap pakai (Kasir/AR, Pembelian/AP, Bookkeeper, Viewer) | **Dinonaktifkan** (cek dasar tetap saja; tidak ada UI/API konfigurasi threshold/aturan)                                          |
| **`growth`**     | Menengah | _Sub-ledger_ terpisah + **pengajuan perubahan role divisi terdelegasi** (`PENDING_APPROVAL` → approval Owner/Admin)                                                                          | **Aturan AI Kustom Dasar dibuka** (toleransi rekonsiliasi, threshold _cut-off_ hari, aturan duplikasi faktur)                    |
| **`enterprise`** | Besar    | Seluruh **12 divisi aktif**, _Maker → Checker → Dual Approval_ ketat (`admin` + `internal_control`), AI Financial Tracer penuh, dan Executive Dashboard (`LOCKED` snapshots saja)            | **Aturan AI Kustom Penuh dibuka** (threshold anomali per divisi, aturan reklasifikasi, bobot risiko SoD, kebijakan _stale lock_) |

### Aturan Onboarding & Perpindahan Mode

- Dipicu tepat setelah pembuatan perusahaan (`company_id` dan kode perusahaan rotasi dibuat; kode tetap tampil & mudah disalin).
- Tersedia tombol aman **"Lewati / Skip"** yang menetapkan `operating_mode` default ke **`lean`**.
- Dapat diubah kapan saja melalui Pengaturan Perusahaan (`PATCH /api/v1/companies/:id/mode`, khusus `owner`/`admin`).
- **Soft-Switch (Berlaku ke Depan):** Perubahan mode hanya menerapkan kontrol baru (`dual approval`, _close checklist_ 12 divisi) pada periode **`OPEN`**. Periode **`LOCKED`** tetap _immutable_, dan penurunan mode hanya menyembunyikan divisi non-inti di UI tanpa menghapus data historis.

---

## 4. Struktur 12 Divisi SaaS & RBAC Hierarkis Terdelegasi

Tidak ada peran IT internal tenant; dukungan teknis ditangani secara eksternal oleh **Platform Support / IT Call Center `Aruna`**.

| #   | Kode Divisi (`division`) | Cakupan Operasional                                                                          |
| :-- | :----------------------- | :------------------------------------------------------------------------------------------- |
| 1   | `corpsec_legal`          | Corporate Secretary & Legal — Ekuitas, IP, kontrak, CALK                                     |
| 2   | `fpa_strategy`           | FP&A / Strategy — Target kuartalan, anggaran _cost center_, varians, _forecast_ 1Q           |
| 3   | `treasury`               | Treasury & Cash Management — Kas/bank, pinjaman, valas (FX), rekonsiliasi bank               |
| 4   | `ar_billing`             | Sales, Billing & AR — Faktur terbuka, penjualan, retur, pendapatan ditangguhkan              |
| 5   | `ap_procurement`         | Procurement & AP — PO, penerimaan barang, tagihan vendor, pembayaran                         |
| 6   | `warehouse_inventory`    | Warehouse & Supply Chain — _Stock opname_, mutasi, penyesuaian COGS                          |
| 7   | `operations_assets`      | Operations & Asset Management — Aset tetap, jadwal & _run_ penyusutan                        |
| 8   | `hr_payroll`             | HR & Payroll — Beban gaji akrual, tunjangan, alokasi _cost center_                           |
| 9   | `tax`                    | Tax — Pajak dibayar di muka, utang pajak, pajak tangguhan, rekonsiliasi fiskal               |
| 10  | `accounting_gl`          | Accounting / General Ledger — CoA, konsolidasi, cek keseimbangan, draf tutup buku            |
| 11  | `internal_control`       | Internal Control & Risk — Cek SoD, validasi anomali, _dual approval_                         |
| 12  | `internal_audit`         | Internal Audit / Final Audit — Audit penuh _read-only_, review temuan AI, rekomendasi _lock_ |

### Hierarki Kewenangan & Aktor Khusus

- **Level 1 — `owner` / Main `admin`**: Kendali penuh atas _role template_, `operating_mode`, rotasi kode perusahaan, dan keputusan akhir (`APPROVED`/`REJECTED`) atas permintaan perubahan role.
- **Level 2 — `division_admin`**: Dapat menyusun dan mengajukan `role_change_requests` (`PENDING_APPROVAL`) **khusus untuk anggota di dalam divisinya sendiri**. Perubahan baru berlaku setelah disetujui `owner`/main `admin`.
- **Level 3 — Staff / Maker / Checker / Viewer**: Menjalankan operasional harian sesuai `group`, `division`, dan _array_ `permissions` (`module:action`).
- **`executive` (Eksekutif / Dewan)**: Konsumen _read-only_ khusus _snapshot_ final yang sudah **`APPROVED` & `LOCKED`** serta _sign-off_ strategis; bukan _maker_ harian.
- **Platform Support / IT Call Center**: Eskalasi eksternal melalui tim dukungan `Aruna` (bukan role di dalam tenant).

---

## 5. Notifikasi Otomatis Resend (`arunaid.web.id`)

Email terdeduplikasi dan dibatasi lajunya (_rate-limited_) dikirim untuk:

1. Pengajuan **`role_change_request`** baru yang menunggu persetujuan `owner`/main `admin`.
2. Keputusan **`APPROVED`** atau **`REJECTED`** atas pengajuan perubahan role.
3. **Rotasi kode perusahaan** (rutin terjadwal maupun manual anti-bocor).
4. Invalidasi **`ai_traces` / `ai_findings`** aktif menjadi **`STALE`**.

---

## 6. Mode-Aware Gemini AI Financial Tracer & Executive Dashboard

Satu layanan AI Financial Tracer menyesuaikan kedalaman penelusuran (`trace_depth`), cakupan kalkulasi, ketatnya `STALE`, nada keluaran, dan akses aturan kustom secara otomatis berdasarkan `operating_mode`:

- **`basic` (`lean`)**: Fokus kas/bank inti, transaksi harian, saldo awal sederhana, duplikasi struk, salah kategori biaya/kas, varians minor, dan _runway_ kasar. Peringatan `STALE` ringan; bahasa ringkas ramah pemilik UMKM. **Aturan AI kustom DINONAKTIFKAN**.
- **`standard` (`growth`)**: Menambah _sub-ledger_ AR/AP, persediaan dasar, rekonsiliasi bank, deteksi _cut-off_ akhir bulan, duplikasi faktur, mutasi stok tidak wajar, margin kategori, dan tren QoQ dasar. Pelacakan `STALE` aktif saat tutup buku. **Aturan AI kustom dasar DIBUKA**.
- **`full` (`enterprise`)**: _End-to-end_ lintas 12 divisi, aset tetap, akrual, pajak, _cost center_, anomali lintas divisi, reklasifikasi kompleks, risiko SoD, DuPont penuh, rasio, _cash waterfall_, dan _forecast_ 1Q. Verifikasi `state_hash` ketat, `STALE` memblokir _period lock_ + alert Resend wajib. **Aturan AI kustom penuh DIBUKA**.

### Spesifikasi 6 Chart Executive Dashboard (Hanya dari Snapshot `LOCKED`)

1. **Waterfall**: _Net Income_ → _Working Capital Deltas_ → _Operating Cash Flow_ → _Ending Cash_.
2. **Stacked Bar & Margin Trend (QoQ/YoY)**: Revenue, COGS, OPEX, EBIT, GPM, OPM, NPM.
3. **Balance Sheet Composition & Leverage**: DAR, DER, _Equity Multiplier_.
4. **DuPont Decomposition Tree**: `ROE = NPM × TATO × Equity Multiplier`.
5. **AI Trace & Anomaly Heatmap**: Temuan per divisi, _severity_, tingkat persetujuan, dan jejak audit.
6. **Cash Runway & 1Q Forecast Band**: Skenario _low/base/high_ dibanding aktual.

---

## 7. Kebutuhan Non-Fungsional & Metrik Keberhasilan

- **Presisi Finansial:** `NUMERIC(18, 2)` di PostgreSQL dan _integer minor unit_/_decimal_ di Go (tanpa `float64`).
- **Isolasi Tenant & Sesi:** RLS aktif per `company_id`; `member_version` menolak token/konteks sesi lama (`MEMBERSHIP_UPDATED`).
- **Anti-Halusinasi AI:** Output berstatus `AI_SUGGESTED`, terikat `period_id` dan `state_hash`, wajib lewat `verifier.go` dan persetujuan manusia sebelum masuk _snapshot_ `LOCKED`.
- **KPI:** 0 jurnal `posted` tidak seimbang; 0 mutasi pada periode `LOCKED`; 0 perubahan saldo oleh AI tanpa persetujuan manusia; 100% perubahan `operating_mode` dan role tercatat di `audit_logs`.
