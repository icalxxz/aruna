# Business Specification Document (BSD) — **aruna.org**

**Versi:** 2.0 (Synced with PRD v2.0 & `A.1.0.0.0.md`: Operating Modes, Soft-Switch, SoD, Permission Ceiling, `member_version`, AI Tracer Lifecycle)  
**Tanggal:** 25 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Tujuan Bisnis & Prinsip Sumber Kebenaran
**aruna.org** menjaga konsistensi akuntansi akrual, pemisahan tugas (*Segregation of Duties* / SoD), dan auditabilitas penuh pada tiga mode operasi (**`lean`**, **`growth`**, **`enterprise`**).
* **Buku besar & angka final:** Supabase PostgreSQL (`NUMERIC(18, 2)`, *composite FK*, *trigger* immutability, `executive_snapshots`).
* **Identitas, hierarki divisi & RBAC:** Firebase Auth + Cloud Firestore (`company_members`, `role_change_requests`, *preset templates*, `member_version`).
* **Notifikasi:** Resend (`arunaid.web.id`) dengan *deduplication*/*idempotency*.
* **AI Financial Tracer:** Gemini API bersifat *read-only* terhadap data keuangan dan tidak pernah memutasi saldo secara langsung.

---

## 2. Aturan Saldo Awal (`opening_balance`) & Roll-Forward
1. **Roll-Forward dari Periode Terkunci:** Saldo akhir dari periode sebelumnya yang sudah berstatus **`LOCKED`** di-*roll-forward* secara deterministik menjadi `opening_balance` periode berikutnya.
2. **Rincian Sub-Ledger Awal:** Sebelum periode operasional pertama ditutup, saldo awal wajib mencakup rincian Kas/Bank & *in-transit*, faktur terbuka AR/AP, Persediaan per SKU/gudang, Aset Tetap (harga perolehan, masa manfaat, akumulasi penyusutan), Beban Gaji Akrual, Pajak, dan Ekuitas/Modal.
3. **Keseimbangan Wajib:** Total saldo awal aset wajib sama dengan total liabilitas ditambah ekuitas (`Assets = Liabilities + Equity`).

---

## 3. Aturan Flow vs Stock Kuartalan (QoQ & YoY)
* **Akun Stock (Neraca / *Balance Sheet*):** Diambil sebagai saldo **kumulatif per tanggal akhir periode** (`closing_balance`), tidak dijumlahkan antar kuartal.
* **Akun Flow (Laba Rugi & Arus Kas):** Diambil sebagai **mutasi bersih selama rentang periode** (`start_date` s.d. `end_date`).
* **Perbandingan QoQ:** Membandingkan periode `Q(n)` terhadap `Q(n-1)` yang telah `LOCKED` (atau periode pembanding yang setara).
* **Perbandingan YoY:** Membandingkan periode `Q(n)` tahun `T` terhadap `Q(n)` tahun `T-1`.
* **Rasio & DuPont:** Jika penyebut bernilai nol (mis. rata-rata aset/ekuitas = 0), sistem mengembalikan `null` / indikator `N/A` alih-alih `NaN`/`Infinity`.

---

## 4. Aturan Soft-Switch `operating_mode` (`OPEN` vs `LOCKED`)
1. **Perubahan Bersifat *Forward-Looking*:** Mengubah mode (`lean` ↔ `growth` ↔ `enterprise`) melalui `PATCH /api/v1/companies/:id/mode` (khusus `owner`/`admin`) **hanya berlaku pada periode berstatus `OPEN`**.
2. **Immutability Periode `LOCKED`:** Periode yang sudah `LOCKED` beserta `executive_snapshots`-nya tidak pernah diubah ulang maupun dihapus ketika mode dinaikkan atau diturunkan.
3. **Downgrade Aman:** Penurunan mode hanya menyembunyikan divisi/modul non-inti di UI tanpa menghapus data historis atau log audit.
4. **Auto-Seed Aturan AI saat Upgrade:** Saat berpindah dari `lean` ke `growth` atau `enterprise`, backend otomatis menanam (*seed*) *ruleset* default yang aman pada `ai_trace_rules` agar konfigurasi tidak pernah kosong.
5. **Audit Trail:** Setiap perubahan mode wajib mencatat baris *append-only* pada `audit_logs` (`actor_uid`, `old_value`, `new_value`, `reason`, `timestamp`).

---

## 5. Maker → Checker → Approver, SoD & Permission Ceiling

### 5.1 Pemisahan Tugas (SoD)
* **Anti Self-Approval:** Pengguna yang sama (`actor_uid`) **dilarang** menjadi *maker* sekaligus *approver* (atau *dual approver*) pada jurnal maupun temuan AI yang sama.
* **Dual Approval (`OPEN` period):**
  * Mode **`lean`**: Persetujuan *owner*/main `admin` yang disederhanakan.
  * Mode **`growth`** & **`enterprise`**: *Maker → Checker → Dual Approval* (`admin` + `supervisor` / `internal_control`) wajib sebelum jurnal berubah menjadi `posted`.
* **Aktor `executive`:** Hanya memiliki hak baca (*read-only*) terhadap `executive_snapshots` yang berstatus **`LOCKED`** dan tidak boleh membuat, mengajukan, atau menyetujui jurnal harian.

### 5.2 Permission Ceiling untuk `division_admin`
* `division_admin` hanya boleh mengajukan `role_change_requests` untuk anggota di dalam **`division`-nya sendiri**.
* `division_admin` **dilarang** mengusulkan:
  * Akses lintas divisi (*cross-division escalation*).
  * Izin sensitif seperti `periods:lock` atau modifikasi hak akses divisi `internal_audit`.
  * Persetujuan terhadap permintaannya sendiri (*self-approval*).

### 5.3 Siklus `role_change_requests` & TTL Expiry
1. `division_admin` mengajukan draf perubahan (`status: PENDING_APPROVAL`) yang menyimpan *diff* `old_permissions` vs `new_permissions`.
2. Mendukung persetujuan/penolakan satuan maupun *batch* oleh `owner`/main `admin`.
3. **Automatic TTL (`expires_at`):** Default **7 hari**. Permintaan yang melewati `expires_at` otomatis dianggap kedaluwarsa (`EXPIRED`) dan tidak dapat disetujui tanpa pengajuan ulang.
4. Seluruh keputusan (`APPROVED`/`REJECTED`) memicu notifikasi email Resend dan baris *append-only* `audit_logs`.

---

## 6. Invalidasi Sesi `member_version` (Transfer / Perubahan Role)
1. Saat perubahan role/divisi atau transfer anggota berstatus **`APPROVED`**:
   * Dokumen `company_members` diperbarui.
   * Nilai integer **`member_version`** (*session epoch*) dinaikkan (`+1`).
   * *Cache* RBAC di Go langsung di-*invalidate*.
2. Setiap *request* API berikutnya yang membawa `member_version` usang wajib ditolak dengan HTTP **`409 Conflict`** atau **`403 Forbidden`** dan body **`code: "MEMBERSHIP_UPDATED"`**.
3. Klien wajib me-reset *workspace* aktif dan meminta masuk kembali dengan konteks role terbaru (menggunakan **kode perusahaan rotasi aktif** saat bergabung/verifikasi ulang lintas perusahaan atau bila kebijakan perusahaan mewajibkannya).

---

## 7. Siklus Hidup AI Tracer (`AI_SUGGESTED` → `APPROVED` → `LOCKED`)

### 7.1 Aturan Gating Kustomisasi AI (`ai_trace_rules`)
* **`lean` (`basic`):** Konfigurasi aturan/threshold AI kustom **DINONAKTIFKAN**. API `PUT /api/v1/ai-traces/rules` ditolak dengan **`403 Forbidden`** dan **`code: "FEATURE_NOT_AVAILABLE_IN_MODE"`**.
* **`growth` (`standard`):** Aturan dasar **DIBUKA** (toleransi rekonsiliasi, threshold *cut-off* hari, aturan duplikasi faktur).
* **`enterprise` (`full`):** Aturan penuh per divisi **DIBUKA** (threshold anomali per divisi, aturan reklasifikasi, bobot risiko SoD, dan kebijakan *stale lock*).

### 7.2 Siklus Temuan & Proteksi `STALE` Mode-Aware
1. **Generate:** `ai_traces` mencatat `trace_depth` (`basic`|`standard`|`full`) dan `state_hash` deterministik dari data periode saat *run*. Seluruh temuan awal berstatus **`AI_SUGGESTED`**.
2. **Review Manusia:** Reviewer berwenang (bukan *maker* objek terkait) memberi status **`APPROVED`**, **`REJECTED`**, atau **`NEEDS_REVISION`** disertai `review_note`.
3. **Mutasi Baru → `STALE`:** Jika ada jurnal atau entri *sub-ledger* baru yang di-*post*/dimutasi pada periode `OPEN` yang sama setelah `trace` selesai, *trace* dan temuan aktif otomatis berubah menjadi **`STALE`**:
   * `basic` (`lean`): Peringatan ringan sebelum tutup buku.
   * `standard` (`growth`): Pelacakan aktif pada *close checklist* periode.
   * `full` (`enterprise`): **Memblokir *period lock*** (*lock-blocking*) dan wajib mengirim notifikasi Resend (`arunaid.web.id`).
4. **Publish Snapshot:** Hanya setelah temuan relevan ditinjau, jurnal penyesuaian dieksekusi lewat *double-entry* PostgreSQL, dan periode dikunci (**`LOCKED`**), sistem menerbitkan `executive_snapshots` untuk Executive Dashboard.

---

## 8. Aturan Rotasi Kode & Notifikasi Resend
* **Kode Rutin (7 hari / `ROUTINE_CODE_ROTATION_DAYS`):** Broadcast ke admin & anggota aktif; seluruh pengguna termasuk admin wajib verifikasi ulang.
* **Kode Manual / Anti-Bocor:** Broadcast ke penerima aktif; karyawan wajib verifikasi ulang, admin tetap aktif.
* **Notifikasi Event Baru v2.0:** `role_change_request` baru, keputusan `APPROVED`/`REJECTED`, rotasi kode, dan invalidasi `STALE` AI (deduplikasi via `Idempotency-Key` / *rate limiting*).

---

## 9. Kriteria Penerimaan Bisnis (Acceptance Criteria)
* `PATCH /api/v1/companies/:id/mode` dari `lean` ke `enterprise` tidak mengubah periode `LOCKED` dan menanam aturan AI default.
* `division_admin` gagal mengajukan akses lintas divisi, `periods:lock`, atau modifikasi `internal_audit`.
* Permintaan dengan `member_version` lama ditolak dengan `code: "MEMBERSHIP_UPDATED"`.
* `PUT /api/v1/ai-traces/rules` pada mode `lean` ditolak dengan `403` dan `code: "FEATURE_NOT_AVAILABLE_IN_MODE"`.
* Executive Dashboard hanya menampilkan data dari baris `executive_snapshots` milik periode `LOCKED`.
