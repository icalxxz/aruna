# Product Requirements Document (PRD) — **aruna.org**

**Versi:** 2.0 (Enterprise Expansion: Operating Modes, 12 SaaS Divisions, Delegated RBAC, Mode-Aware AI Financial Tracer & Executive Dashboard)  
**Tanggal:** 25 Desember 2026  
**Pemilik / Penulis:** Faishal Candra Adilah (`icalxxz`)  
**Blueprint Referensi:** [`A.1.0.0.0.md`](file:///D:/aruna/GDGoC_BE/doc/A.1.0.0.0.md)  
**Status:** Disetujui untuk implementasi bertahap (Phase 2 selesai; lanjut Phase 3 DB Migrations)

---

## 1. Ringkasan Produk & Visi
**aruna.org** adalah platform *web dashboard* keuangan dan audit perusahaan berbasis **Golang**, **Supabase (PostgreSQL)**, **Firebase Auth & Firestore**, **Resend (`arunaid.web.id`)**, dan **Gemini API**. Versi 2.0 memperluas fondasi *double-entry ledger* menjadi sistem **SaaS keuangan & audit kuartalan yang skalabel** untuk segmen **UMKM (`lean`) → Growth (`growth`) → Enterprise (`enterprise`)**, selaras dengan prinsip akuntansi akrual (`Assets = Liabilities + Equity`, Laporan Laba Rugi, Neraca, Arus Kas, Rasio, DuPont, QoQ/YoY).

Prinsip inti tetap dipertahankan: **PostgreSQL & Golang** menjalankan seluruh kalkulasi deterministik (`NUMERIC(18, 2)` / *integer minor unit*, dilarang `float64`), sementara **Gemini AI Financial Tracer** berperan sebagai penelusur end-to-end, pendeteksi anomali, dan pengusul koreksi (*human-in-the-loop*) tanpa pernah memutasi saldo akhir secara diam-diam.

### Catatan Cakupan Ditunda (Deferred)
* Billing, *subscription*, *plan*, dan integrasi *payment gateway*/QRIS **belum diimplementasikan**.
* Namun, field `operating_mode` dirancang bersih agar tabel `plans`/`subscriptions` di masa depan dapat menempel tanpa me-refactor buku besar maupun RBAC.

---

## 2. Tiga Kelompok Operasional Utama (Pemetaan UI & Alur Kerja)

1. **Kelompok 1 — Saldo Awal (`opening_balance`)**
   * Mendukung *roll-forward* dari *snapshot* periode terkunci (`LOCKED`) sebelumnya serta *sub-ledger* awal terperinci: Kas/Bank & *in-transit*, Piutang/Utang (AR/AP) faktur terbuka, Persediaan per SKU/gudang, Aset Tetap + masa manfaat & akumulasi penyusutan, Beban Gaji Akrual (*accrued payroll*), Pajak, dan Ekuitas/Modal.
2. **Kelompok 2 — Audit Transaksi per Periode (`period_audit`)**
   * *Sub-ledger* operasional terpisah dari jurnal manual: AR (*Order-to-Cash*), AP (*Procure-to-Pay*), Persediaan/COGS, Treasury/Rekonsiliasi Bank, Payroll/Akrual/Penyusutan, dan penyesuaian Pajak.
   * Alur **Maker → Checker → Dual Approval** (`admin` + `supervisor` / `internal_control`) sebelum *posting* ke buku besar (ditegakkan sesuai `operating_mode` aktif untuk periode `OPEN`).
3. **Kelompok 3 — Audit Hasil Akhir (`final_audit`)**
   * *Close checklist* per divisi, Laporan Laba Rugi (*Income Statement*), Neraca (*Balance Sheet*), Arus Kas (*Cash Flow* langsung/tidak langsung), Perubahan Ekuitas, Rasio (Likuiditas, Leverage, Aktivitas, Profitabilitas, DuPont), perbandingan QoQ/YoY, temuan AI Tracer, Jejak Audit (*Audit Trail*), dan Penguncian Periode Final (*Final Period Lock*).

---

## 3. Mode Operasi Tenant (`operating_mode`) & Onboarding

Satu skema DB dan RBAC terpadu melayani seluruh skala bisnis. Kompleksitas UI dan ketatnya alur kerja menyesuaikan konfigurasi tenant (tanpa verifikasi dokumen legal saat pendaftaran):

| Mode | Target | Modul & Kontrol Aktif | Aturan AI Kustom |
| :--- | :--- | :--- | :--- |
| **`lean`** | UMKM | Modul inti (Kas/Bank, Penjualan/AR, Pembelian/AP, GL dasar), persetujuan *owner* sederhana, UI ringan, dan **Role Preset Templates** siap pakai (Kasir/AR, Pembelian/AP, Bookkeeper, Viewer) | **Dinonaktifkan** (cek dasar tetap saja; tidak ada UI/API konfigurasi threshold/aturan) |
| **`growth`** | Menengah | *Sub-ledger* terpisah + **pengajuan perubahan role divisi terdelegasi** (`PENDING_APPROVAL` → approval Owner/Admin) | **Aturan AI Kustom Dasar dibuka** (toleransi rekonsiliasi, threshold *cut-off* hari, aturan duplikasi faktur) |
| **`enterprise`** | Besar | Seluruh **12 divisi aktif**, *Maker → Checker → Dual Approval* ketat (`admin` + `internal_control`), AI Financial Tracer penuh, dan Executive Dashboard (`LOCKED` snapshots saja) | **Aturan AI Kustom Penuh dibuka** (threshold anomali per divisi, aturan reklasifikasi, bobot risiko SoD, kebijakan *stale lock*) |

### Aturan Onboarding & Perpindahan Mode
* Dipicu tepat setelah pembuatan perusahaan (`company_id` dan kode perusahaan rotasi dibuat; kode tetap tampil & mudah disalin).
* Tersedia tombol aman **"Lewati / Skip"** yang menetapkan `operating_mode` default ke **`lean`**.
* Dapat diubah kapan saja melalui Pengaturan Perusahaan (`PATCH /api/v1/companies/:id/mode`, khusus `owner`/`admin`).
* **Soft-Switch (Berlaku ke Depan):** Perubahan mode hanya menerapkan kontrol baru (`dual approval`, *close checklist* 12 divisi) pada periode **`OPEN`**. Periode **`LOCKED`** tetap *immutable*, dan penurunan mode hanya menyembunyikan divisi non-inti di UI tanpa menghapus data historis.

---

## 4. Struktur 12 Divisi SaaS & RBAC Hierarkis Terdelegasi

Tidak ada peran IT internal tenant; dukungan teknis ditangani secara eksternal oleh **Platform Support / IT Call Center `aruna.org`**.

| # | Kode Divisi (`division`) | Cakupan Operasional |
| :--- | :--- | :--- |
| 1 | `corpsec_legal` | Corporate Secretary & Legal — Ekuitas, IP, kontrak, CALK |
| 2 | `fpa_strategy` | FP&A / Strategy — Target kuartalan, anggaran *cost center*, varians, *forecast* 1Q |
| 3 | `treasury` | Treasury & Cash Management — Kas/bank, pinjaman, valas (FX), rekonsiliasi bank |
| 4 | `ar_billing` | Sales, Billing & AR — Faktur terbuka, penjualan, retur, pendapatan ditangguhkan |
| 5 | `ap_procurement` | Procurement & AP — PO, penerimaan barang, tagihan vendor, pembayaran |
| 6 | `warehouse_inventory` | Warehouse & Supply Chain — *Stock opname*, mutasi, penyesuaian COGS |
| 7 | `operations_assets` | Operations & Asset Management — Aset tetap, jadwal & *run* penyusutan |
| 8 | `hr_payroll` | HR & Payroll — Beban gaji akrual, tunjangan, alokasi *cost center* |
| 9 | `tax` | Tax — Pajak dibayar di muka, utang pajak, pajak tangguhan, rekonsiliasi fiskal |
| 10 | `accounting_gl` | Accounting / General Ledger — CoA, konsolidasi, cek keseimbangan, draf tutup buku |
| 11 | `internal_control` | Internal Control & Risk — Cek SoD, validasi anomali, *dual approval* |
| 12 | `internal_audit` | Internal Audit / Final Audit — Audit penuh *read-only*, review temuan AI, rekomendasi *lock* |

### Hierarki Kewenangan & Aktor Khusus
* **Level 1 — `owner` / Main `admin`**: Kendali penuh atas *role template*, `operating_mode`, rotasi kode perusahaan, dan keputusan akhir (`APPROVED`/`REJECTED`) atas permintaan perubahan role.
* **Level 2 — `division_admin`**: Dapat menyusun dan mengajukan `role_change_requests` (`PENDING_APPROVAL`) **khusus untuk anggota di dalam divisinya sendiri**. Perubahan baru berlaku setelah disetujui `owner`/main `admin`.
* **Level 3 — Staff / Maker / Checker / Viewer**: Menjalankan operasional harian sesuai `group`, `division`, dan *array* `permissions` (`module:action`).
* **`executive` (Eksekutif / Dewan)**: Konsumen *read-only* khusus *snapshot* final yang sudah **`APPROVED` & `LOCKED`** serta *sign-off* strategis; bukan *maker* harian.
* **Platform Support / IT Call Center**: Eskalasi eksternal melalui tim dukungan `aruna.org` (bukan role di dalam tenant).

---

## 5. Notifikasi Otomatis Resend (`arunaid.web.id`)
Email terdeduplikasi dan dibatasi lajunya (*rate-limited*) dikirim untuk:
1. Pengajuan **`role_change_request`** baru yang menunggu persetujuan `owner`/main `admin`.
2. Keputusan **`APPROVED`** atau **`REJECTED`** atas pengajuan perubahan role.
3. **Rotasi kode perusahaan** (rutin terjadwal maupun manual anti-bocor).
4. Invalidasi **`ai_traces` / `ai_findings`** aktif menjadi **`STALE`**.

---

## 6. Mode-Aware Gemini AI Financial Tracer & Executive Dashboard

Satu layanan AI Financial Tracer menyesuaikan kedalaman penelusuran (`trace_depth`), cakupan kalkulasi, ketatnya `STALE`, nada keluaran, dan akses aturan kustom secara otomatis berdasarkan `operating_mode`:

* **`basic` (`lean`)**: Fokus kas/bank inti, transaksi harian, saldo awal sederhana, duplikasi struk, salah kategori biaya/kas, varians minor, dan *runway* kasar. Peringatan `STALE` ringan; bahasa ringkas ramah pemilik UMKM. **Aturan AI kustom DINONAKTIFKAN**.
* **`standard` (`growth`)**: Menambah *sub-ledger* AR/AP, persediaan dasar, rekonsiliasi bank, deteksi *cut-off* akhir bulan, duplikasi faktur, mutasi stok tidak wajar, margin kategori, dan tren QoQ dasar. Pelacakan `STALE` aktif saat tutup buku. **Aturan AI kustom dasar DIBUKA**.
* **`full` (`enterprise`)**: *End-to-end* lintas 12 divisi, aset tetap, akrual, pajak, *cost center*, anomali lintas divisi, reklasifikasi kompleks, risiko SoD, DuPont penuh, rasio, *cash waterfall*, dan *forecast* 1Q. Verifikasi `state_hash` ketat, `STALE` memblokir *period lock* + alert Resend wajib. **Aturan AI kustom penuh DIBUKA**.

### Spesifikasi 6 Chart Executive Dashboard (Hanya dari Snapshot `LOCKED`)
1. **Waterfall**: *Net Income* → *Working Capital Deltas* → *Operating Cash Flow* → *Ending Cash*.
2. **Stacked Bar & Margin Trend (QoQ/YoY)**: Revenue, COGS, OPEX, EBIT, GPM, OPM, NPM.
3. **Balance Sheet Composition & Leverage**: DAR, DER, *Equity Multiplier*.
4. **DuPont Decomposition Tree**: `ROE = NPM × TATO × Equity Multiplier`.
5. **AI Trace & Anomaly Heatmap**: Temuan per divisi, *severity*, tingkat persetujuan, dan jejak audit.
6. **Cash Runway & 1Q Forecast Band**: Skenario *low/base/high* dibanding aktual.

---

## 7. Kebutuhan Non-Fungsional & Metrik Keberhasilan
* **Presisi Finansial:** `NUMERIC(18, 2)` di PostgreSQL dan *integer minor unit*/*decimal* di Go (tanpa `float64`).
* **Isolasi Tenant & Sesi:** RLS aktif per `company_id`; `member_version` menolak token/konteks sesi lama (`MEMBERSHIP_UPDATED`).
* **Anti-Halusinasi AI:** Output berstatus `AI_SUGGESTED`, terikat `period_id` dan `state_hash`, wajib lewat `verifier.go` dan persetujuan manusia sebelum masuk *snapshot* `LOCKED`.
* **KPI:** 0 jurnal `posted` tidak seimbang; 0 mutasi pada periode `LOCKED`; 0 perubahan saldo oleh AI tanpa persetujuan manusia; 100% perubahan `operating_mode` dan role tercatat di `audit_logs`.
