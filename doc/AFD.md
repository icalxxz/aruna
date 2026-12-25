# Architecture & Feature Document (AFD) — **aruna.org**

**Versi:** 2.0 (Enterprise Expansion: Mermaid Architecture Flows synced with PRD/BSD/TRD v2.0 & `A.1.0.0.0.md`)  
**Tanggal:** 25 Desember 2026  
**Pemilik Proyek:** Faishal Candra Adilah (`icalxxz`)  
**Domain Target:** `aruna.org`  

---

## 1. Gambaran Arsitektur (Hybrid Split & Mode-Aware Grounded AI)
**aruna.org** memisahkan identitas/RBAC hierarkis dari buku besar keuangan serta membungkus **Gemini AI Financial Tracer** dengan kalkulasi deterministik PostgreSQL/Go, `state_hash`, dan verifikasi manusia (*human-in-the-loop*).

* **Firebase Auth + Firestore:** `users`, `companies`, `company_members` (`group`, `division`, `role_scope`, `role_id`, `permissions`, `member_version`), `role_change_requests`, `role_presets`, `code_rotation_logs`.
* **Supabase PostgreSQL:** Double-entry ledger, sub-ledger AR/AP/Inventory/Treasury/Assets, `period_close_checklists`, `ai_trace_rules`, `ai_traces`, `ai_findings`, `executive_snapshots`, `audit_logs` (dengan RLS per `company_id`).
* **Resend (`arunaid.web.id`):** Email terdeduplikasi untuk rotasi kode, antrean persetujuan role, dan invalidasi AI `STALE`.
* **Gemini API:** *Read-only* Tracer dengan `trace_depth` otomatis (`basic` | `standard` | `full`).

---

## 2. Alur 1: Pembuatan Perusahaan & Onboarding `operating_mode`

```mermaid
flowchart TD
    A["Owner daftar via Firebase Auth"] --> B["POST /api/v1/auth/bootstrap"]
    B --> C["Buat company_id UUID + kode rotasi awal"]
    C --> D["Seed Preset Template UMKM (lean)"]
    D --> E["Tampilkan kode perusahaan (copyable)"]
    E --> F{"Pilihan Onboarding"}
    F -- "Lewati / Skip" --> G["operating_mode = lean"]
    F -- "Pilih Mode" --> H["lean / growth / enterprise"]
    H --> I{"Upgrade dari lean?"}
    I -- "Ya" --> J["Auto-seed ai_trace_rules default"]
    I -- "Tidak" --> K["Simpan mode & catat audit_logs"]
    G --> K
    J --> K
    K --> L["Masuk Dashboard sesuai divisi aktif"]
```

---

## 3. Alur 2: Delegated Role Change Request → ACC → Session Invalidation

```mermaid
flowchart TD
    A["division_admin ajukan perubahan role (divisi sendiri)"] --> B{"Cek Permission Ceiling & SoD"}
    B -- "Melanggar (cross-division / periods:lock / internal_audit)" --> C["Tolak 403 Forbidden"]
    B -- "Valid" --> D["Simpan role_change_requests (PENDING_APPROVAL, TTL 7d)"]
    D --> E["Resend kirim notifikasi ke owner/main admin"]
    E --> F{"Keputusan owner/main admin"}
    F -- "Lewat expires_at" --> G["Status EXPIRED"]
    F -- "REJECT" --> H["Status REJECTED + Resend + audit_logs"]
    F -- "APPROVE (single/batch)" --> I["Update company_members + member_version++"]
    I --> J["Invalidate Go RBAC Cache + Resend + audit_logs"]
    J --> K["Request lama dgn member_version usang"]
    K --> L["Tolak 409/403 code: MEMBERSHIP_UPDATED"]
```

---

## 4. Alur 3: Opening Balance & Roll-Forward Lock

```mermaid
flowchart LR
    A["Periode N-1 berstatus LOCKED"] --> B["Ambil closing_balance snapshot"]
    B --> C["POST /api/v1/periods/:id/roll-forward"]
    C --> D["Validasi sub-ledger awal (Kas, AR/AP, Inventory, Aset, Pajak, Ekuitas)"]
    D --> E{"Assets == Liabilities + Equity?"}
    E -- "Tidak" --> F["Tolak & tampilkan selisih"]
    E -- "Ya" --> G["Tulis opening_balance periode N"]
    G --> H["Catat audit_logs & buka periode OPEN"]
```

---

## 5. Alur 4: Audit Transaksi Periode & Dual Approval

```mermaid
flowchart TD
    A["Staff/Maker buat draft sub-ledger atau jurnal"] --> B["Submit ke pending_review"]
    B --> C{"Cek operating_mode pada periode OPEN"}
    C -- "lean" --> D["Approval sederhana owner/admin"]
    C -- "growth / enterprise" --> E["Checker + Dual Approval (admin + supervisor/internal_control)"]
    E --> F{"Maker == Approver? (SoD)"}
    F -- "Ya" --> G["Blokir 403 Forbidden"]
    F -- "Tidak" --> H{"Keduanya APPROVED?"}
    H -- "Ditolak" --> I["Status rejected + rejection_reason"]
    H -- "Ya" --> J["Atomic PostgreSQL posting (debit == credit)"]
    D --> J
    J --> K["Hook: cek ai_traces aktif di periode sama"]
    K --> L["Tandai ai_traces & ai_findings menjadi STALE"]
```

---

## 6. Alur 5: Gemini AI Financial Tracer Loop (Human-in-the-Loop)

```mermaid
flowchart TD
    A["POST /api/v1/ai-traces/run"] --> B["Resolve trace_depth dari operating_mode"]
    B --> C["Query data read-only + hitung state_hash"]
    C --> D["Muat ai_trace_rules (default untuk lean)"]
    D --> E["Panggil Gemini API (structured JSON, read-only)"]
    E --> F["verifier.go validasi ID allowlist & hash"]
    F -- "Gagal" --> G["Tolak output (FAILED)"]
    F -- "Lolos" --> H["Simpan ai_traces (COMPLETED) & ai_findings (AI_SUGGESTED)"]
    H --> I{"Ada mutasi baru di periode OPEN?"}
    I -- "Ya" --> J["Ubah status ke STALE + Resend alert (wajib enterprise)"]
    I -- "Tidak" --> K["Review manusia: APPROVED / REJECTED / NEEDS_REVISION"]
    K --> L["Catat audit_logs & jalankan penyesuaian double-entry manual/terverifikasi"]
```

---

## 7. Alur 6: Period Lock & Publishing Executive Snapshot

```mermaid
flowchart LR
    A["Close Checklist divisi aktif selesai"] --> B{"Mode enterprise & ada AI STALE?"}
    B -- "Ya" --> C["Blokir Lock (STALE_AI_TRACE_BLOCKING_LOCK)"]
    B -- "Tidak" --> D["Validasi saldo & cash flow deterministik"]
    D --> E["Kunci fiscal_periods = LOCKED"]
    E --> F["Hitung 6 chart payload + rasio + DuPont + QoQ/YoY"]
    F --> G["Simpan executive_snapshots (immutable)"]
    G --> H["GET /api/v1/executive/dashboard (read-only executive)"]
```

---

## 8. Ringkasan Guardrail Arsitektur
* **Zero Silent AI Mutation:** AI tidak memiliki akses tulis ke buku besar; hanya manusia melalui mekanisme *double-entry* dan persetujuan yang boleh memutasi saldo.
* **No Dotted-Role Auth Only:** Otorisasi di middleware Go selalu memeriksa kombinasi `division`, `role_scope`, dan array `permissions` (`module:action`).
* **Tenant Isolation:** Setiap query PostgreSQL difilter `company_id` dan dilindungi *composite FK* serta RLS Supabase.
* **Forward-Looking Soft-Switch:** Perubahan `operating_mode` tidak pernah menyentuh periode yang sudah `LOCKED`.
