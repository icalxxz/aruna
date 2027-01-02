# Business Specification Document (BSD) — **Aruna**

**Versi:** 2.0 (Synced with PRD v2.0 & `A.1.0.0.0.md`: Operating Modes, Soft-Switch, SoD, Permission Ceiling, `member_version`, AI Tracer Lifecycle)  
**Tanggal:** 25 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `Aruna`

---

## 1. Tujuan Bisnis & Prinsip Sumber Kebenaran

**Aruna** menjaga konsistensi akuntansi akrual, pemisahan tugas (_Segregation of Duties_ / SoD), dan auditabilitas penuh pada tiga mode operasi (**`lean`**, **`growth`**, **`enterprise`**).

- **Buku besar & angka final:** Supabase PostgreSQL (`NUMERIC(18, 2)`, _composite FK_, _trigger_ immutability, `executive_snapshots`).
- **Identitas, hierarki divisi & RBAC:** Firebase Auth + Cloud Firestore (`company_members`, `role_change_requests`, _preset templates_, `member_version`).
- **Notifikasi:** Resend (`arunaid.web.id`) dengan _deduplication_/_idempotency_.
- **AI Financial Tracer:** Gemini API bersifat _read-only_ terhadap data keuangan dan tidak pernah memutasi saldo secara langsung.

---

## 2. Aturan Saldo Awal (`opening_balance`) & Roll-Forward

1. **Roll-Forward dari Periode Terkunci:** Saldo akhir dari periode sebelumnya yang sudah berstatus **`LOCKED`** di-_roll-forward_ secara deterministik menjadi `opening_balance` periode berikutnya.
2. **Rincian Sub-Ledger Awal:** Sebelum periode operasional pertama ditutup, saldo awal wajib mencakup rincian Kas/Bank & _in-transit_, faktur terbuka AR/AP, Persediaan per SKU/gudang, Aset Tetap (harga perolehan, masa manfaat, akumulasi penyusutan), Beban Gaji Akrual, Pajak, dan Ekuitas/Modal.
3. **Keseimbangan Wajib:** Total saldo awal aset wajib sama dengan total liabilitas ditambah ekuitas (`Assets = Liabilities + Equity`).

---

## 3. Aturan Flow vs Stock Kuartalan (QoQ & YoY)

- **Akun Stock (Neraca / _Balance Sheet_):** Diambil sebagai saldo **kumulatif per tanggal akhir periode** (`closing_balance`), tidak dijumlahkan antar kuartal.
- **Akun Flow (Laba Rugi & Arus Kas):** Diambil sebagai **mutasi bersih selama rentang periode** (`start_date` s.d. `end_date`).
- **Perbandingan QoQ:** Membandingkan periode `Q(n)` terhadap `Q(n-1)` yang telah `LOCKED` (atau periode pembanding yang setara).
- **Perbandingan YoY:** Membandingkan periode `Q(n)` tahun `T` terhadap `Q(n)` tahun `T-1`.
- **Rasio & DuPont:** Jika penyebut bernilai nol (mis. rata-rata aset/ekuitas = 0), sistem mengembalikan `null` / indikator `N/A` alih-alih `NaN`/`Infinity`.

---

## 4. Aturan Soft-Switch `operating_mode` (`OPEN` vs `LOCKED`)

1. **Perubahan Bersifat _Forward-Looking_:** Mengubah mode (`lean` ↔ `growth` ↔ `enterprise`) melalui `PATCH /api/v1/companies/:id/mode` (khusus `owner`/`admin`) **hanya berlaku pada periode berstatus `OPEN`**.
2. **Immutability Periode `LOCKED`:** Periode yang sudah `LOCKED` beserta `executive_snapshots`-nya tidak pernah diubah ulang maupun dihapus ketika mode dinaikkan atau diturunkan.
3. **Downgrade Aman:** Penurunan mode hanya menyembunyikan divisi/modul non-inti di UI tanpa menghapus data historis atau log audit.
4. **Auto-Seed Aturan AI saat Upgrade:** Saat berpindah dari `lean` ke `growth` atau `enterprise`, backend otomatis menanam (_seed_) _ruleset_ default yang aman pada `ai_trace_rules` agar konfigurasi tidak pernah kosong.
5. **Audit Trail:** Setiap perubahan mode wajib mencatat baris _append-only_ pada `audit_logs` (`actor_uid`, `old_value`, `new_value`, `reason`, `timestamp`).

---

## 5. Maker → Checker → Approver, SoD & Permission Ceiling

### 5.1 Pemisahan Tugas (SoD)

- **Anti Self-Approval:** Pengguna yang sama (`actor_uid`) **dilarang** menjadi _maker_ sekaligus _approver_ (atau _dual approver_) pada jurnal maupun temuan AI yang sama.
- **Dual Approval (`OPEN` period):**
  - Mode **`lean`**: Persetujuan _owner_/main `admin` yang disederhanakan.
  - Mode **`growth`** & **`enterprise`**: _Maker → Checker → Dual Approval_ (`admin` + `supervisor` / `internal_control`) wajib sebelum jurnal berubah menjadi `posted`.
- **Aktor `executive`:** Hanya memiliki hak baca (_read-only_) terhadap `executive_snapshots` yang berstatus **`LOCKED`** dan tidak boleh membuat, mengajukan, atau menyetujui jurnal harian.

### 5.2 Permission Ceiling untuk `division_admin`

- `division_admin` hanya boleh mengajukan `role_change_requests` untuk anggota di dalam **`division`-nya sendiri**.
- `division_admin` **dilarang** mengusulkan:
  - Akses lintas divisi (_cross-division escalation_).
  - Izin sensitif seperti `periods:lock` atau modifikasi hak akses divisi `internal_audit`.
  - Persetujuan terhadap permintaannya sendiri (_self-approval_).

### 5.3 Siklus `role_change_requests` & TTL Expiry

1. `division_admin` mengajukan draf perubahan (`status: PENDING_APPROVAL`) yang menyimpan _diff_ `old_permissions` vs `new_permissions`.
2. Mendukung persetujuan/penolakan satuan maupun _batch_ oleh `owner`/main `admin`.
3. **Automatic TTL (`expires_at`):** Default **7 hari**. Permintaan yang melewati `expires_at` otomatis dianggap kedaluwarsa (`EXPIRED`) dan tidak dapat disetujui tanpa pengajuan ulang.
4. Seluruh keputusan (`APPROVED`/`REJECTED`) memicu notifikasi email Resend dan baris _append-only_ `audit_logs`.

---

## 6. Invalidasi Sesi `member_version` (Transfer / Perubahan Role)

1. Saat perubahan role/divisi atau transfer anggota berstatus **`APPROVED`**:
   - Dokumen `company_members` diperbarui.
   - Nilai integer **`member_version`** (_session epoch_) dinaikkan (`+1`).
   - _Cache_ RBAC di Go langsung di-_invalidate_.
2. Setiap _request_ API berikutnya yang membawa `member_version` usang wajib ditolak dengan HTTP **`409 Conflict`** atau **`403 Forbidden`** dan body **`code: "MEMBERSHIP_UPDATED"`**.
3. Klien wajib me-reset _workspace_ aktif dan meminta masuk kembali dengan konteks role terbaru (menggunakan **kode perusahaan rotasi aktif** saat bergabung/verifikasi ulang lintas perusahaan atau bila kebijakan perusahaan mewajibkannya).

---

## 7. Siklus Hidup AI Tracer (`AI_SUGGESTED` → `APPROVED` → `LOCKED`)

### 7.1 Aturan Gating Kustomisasi AI (`ai_trace_rules`)

- **`lean` (`basic`):** Konfigurasi aturan/threshold AI kustom **DINONAKTIFKAN**. API `PUT /api/v1/ai-traces/rules` ditolak dengan **`403 Forbidden`** dan **`code: "FEATURE_NOT_AVAILABLE_IN_MODE"`**.
- **`growth` (`standard`):** Aturan dasar **DIBUKA** (toleransi rekonsiliasi, threshold _cut-off_ hari, aturan duplikasi faktur).
- **`enterprise` (`full`):** Aturan penuh per divisi **DIBUKA** (threshold anomali per divisi, aturan reklasifikasi, bobot risiko SoD, dan kebijakan _stale lock_).

### 7.2 Siklus Temuan & Proteksi `STALE` Mode-Aware

1. **Generate:** `ai_traces` mencatat `trace_depth` (`basic`|`standard`|`full`) dan `state_hash` deterministik dari data periode saat _run_. Seluruh temuan awal berstatus **`AI_SUGGESTED`**.
2. **Review Manusia:** Reviewer berwenang (bukan _maker_ objek terkait) memberi status **`APPROVED`**, **`REJECTED`**, atau **`NEEDS_REVISION`** disertai `review_note`.
3. **Mutasi Baru → `STALE`:** Jika ada jurnal atau entri _sub-ledger_ baru yang di-_post_/dimutasi pada periode `OPEN` yang sama setelah `trace` selesai, _trace_ dan temuan aktif otomatis berubah menjadi **`STALE`**:
   - `basic` (`lean`): Peringatan ringan sebelum tutup buku.
   - `standard` (`growth`): Pelacakan aktif pada _close checklist_ periode.
   - `full` (`enterprise`): **Memblokir _period lock_** (_lock-blocking_) dan wajib mengirim notifikasi Resend (`arunaid.web.id`).
4. **Publish Snapshot:** Hanya setelah temuan relevan ditinjau, jurnal penyesuaian dieksekusi lewat _double-entry_ PostgreSQL, dan periode dikunci (**`LOCKED`**), sistem menerbitkan `executive_snapshots` untuk Executive Dashboard.

---

## 8. Aturan Rotasi Kode & Notifikasi Resend

- **Kode Rutin (7 hari / `ROUTINE_CODE_ROTATION_DAYS`):** Broadcast ke admin & anggota aktif; seluruh pengguna termasuk admin wajib verifikasi ulang.
- **Kode Manual / Anti-Bocor:** Broadcast ke penerima aktif; karyawan wajib verifikasi ulang, admin tetap aktif.
- **Notifikasi Event Baru v2.0:** `role_change_request` baru, keputusan `APPROVED`/`REJECTED`, rotasi kode, dan invalidasi `STALE` AI (deduplikasi via `Idempotency-Key` / _rate limiting_).

---

## 9. Kriteria Penerimaan Bisnis (Acceptance Criteria)

- `PATCH /api/v1/companies/:id/mode` dari `lean` ke `enterprise` tidak mengubah periode `LOCKED` dan menanam aturan AI default.
- `division_admin` gagal mengajukan akses lintas divisi, `periods:lock`, atau modifikasi `internal_audit`.
- Permintaan dengan `member_version` lama ditolak dengan `code: "MEMBERSHIP_UPDATED"`.
- `PUT /api/v1/ai-traces/rules` pada mode `lean` ditolak dengan `403` dan `code: "FEATURE_NOT_AVAILABLE_IN_MODE"`.
- Executive Dashboard hanya menampilkan data dari baris `executive_snapshots` milik periode `LOCKED`.
