# Checklist & Panduan Testing Backend — **Aruna**

**Terakhir diperbarui:** 20 Desember 2026  
**Basis:** `cmd/api/main.go`, `internal/routes/routes.go`, `PRD.md` v1.1, `TRD.md` v1.1

> **Catatan Format Uang (`utils.Money`):**
>
> - Pada **jurnal & sub-ledger** (`debit`, `credit`, `subtotal`, `tax_amount`, `total_amount`, `unit_price`, `line_total`, `amount`, `allocated_amount`, `matched_amount`, `acquisition_cost`, `salvage_value`), JSON memakai **integer minor unit** (contoh: `100000` = `1000.00`).
> - Pada **`POST /api/v1/forecasts/1q`** (`opening_cash`, `scheduled_ar`, `scheduled_ap`, `fixed_opex`), JSON memakai **string desimal** (contoh: `"100000.00"`).

---

## 1. Automated Testing (CLI)

Jalankan dari root repository (`D:\GDGoC_BE`):

- [ ] **Build seluruh package**
  ```powershell
  go build ./...
  ```
- [ ] **Unit test & router RBAC/scope test (tanpa kredensial eksternal)**

  ```powershell
  go test -v ./internal/...
  ```

  Cakupan paket yang harus `PASS`:
  - `internal/ai`: `TestGeminiClientGenerateAuditAndVerify`, `TestGeminiClientRetriesOnTransientError`, `TestLoadRules`, `TestVerifyAuditOutput`
  - `internal/controllers`: `TestForecastControllerCreate1Q`, `TestAuditControllerUpdateFinding`, `TestAuthBootstrapAndJoin`, `TestMemberApproveAndRevokeInvalidatesCache`, `TestCodeControllerRotateManual`, `TestSubledgerMasterControllerPartyPreserveIsActiveAndFXValidation`, `TestSubledgerDocControllerScopeAndLifecycle`, `TestSubledgerTreasuryControllerAutoDraftJournal`, `TestSubledgerAssetControllerStraightLineDepreciation`
  - `internal/middleware`: `TestFirebaseAuthMiddleware`, `TestRBACAndScope`, `TestMemberCacheTTLAndInvalidate`
  - `internal/routes`: `TestSubledgerRoutesRBACAndScopes`
  - `internal/services`: `TestAuditServiceVerifiesBeforeSaving`, `TestCashflowServiceDeterministicSHA256`, `TestCodeRotationSchedulerRunsOnlyDueCompanies`, `TestCodeRotationRoutineAndManual`, `TestSendCompanyCodeEmail`, `TestSendCompanyCodeEmailRejectsOnboardingInProd`, `TestComputeDeterministic1QReproducible`, `TestDualApprovalAndReversalLifecycle`
  - `internal/utils`: `TestParseMoneyAndString`, `TestIsBalanced`, `TestHashAndIdempotencyKey`

- [ ] **Integration test live Supabase PostgreSQL** (memerlukan `DATABASE_URL` di `.env`)
  ```powershell
  go test -tags=integration -v ./internal/repositories/...
  ```
  Cakupan yang harus `PASS`:
  - `TestLedgerTriggersAndImmutability` (periode `locked`, keseimbangan debit/kredit, wajib _dual-approval_, _immutability_ jurnal & baris `posted`, transisi `posted -> reversed`)
  - `TestRLSTenantIsolation` (RLS aktif di 10 tabel inti & isolasi `app.current_company_id` pada role `authenticated`)
  - `TestSubledgerRLSAndEndToEndOps` (RLS aktif di 14 tabel sub-ledger + alur CRUD master data, dokumen + lines, alokasi & guard _over-allocation_, rekonsiliasi & guard duplikasi, aset tetap + penyusutan, dan lampiran)

---

## 2. Persiapan Uji Manual HTTP

1. Pastikan `.env` sudah terisi (`DATABASE_URL`, `FIREBASE_PROJECT_ID`, `FIREBASE_CREDENTIALS_FILE`, `RESEND_API_KEY`, `RESEND_FROM_EMAIL`, `CODE_PEPPER`, `GEMINI_API_KEY`).
2. Pastikan keempat migrasi di `supabase/migrations/` sudah dijalankan:
   - `20261220140001_init_ledger_schema.sql`
   - `20261220140002_rls_policies.sql`
   - `20261220140003_ai_forecast_runs.sql`
   - `20261220140004_sub_ledger_schema.sql`
3. Jalankan server:
   ```powershell
   go run ./cmd/api
   ```
4. Siapkan variabel environment shell (PowerShell) untuk mempermudah testing:
   ```powershell
   $BASE = "http://localhost:8080"
   $ADMIN_TOKEN = "<FIREBASE_ID_TOKEN_ADMIN>"
   $SUP_TOKEN = "<FIREBASE_ID_TOKEN_SUPERVISOR>"
   $STAFF_TOKEN = "<FIREBASE_ID_TOKEN_STAFF>"
   ```

---

## 3. Checklist Endpoint Publik & Kesiapan Sistem

- [ ] `GET /health` → `200 OK`, pastikan `status: "ok"`, `db_connected: true`, `firebase_configured: true`.
- [ ] `GET /health/db` → `200 OK`, pastikan `database: "connected"`.
- [ ] `GET /api/v1/ai/status` → `200 OK`, pastikan `provider`, `model`, `api_key_configured`, `email_configured`, `rules_version`, `rules_sha256` muncul dan **tidak pernah** membocorkan `GEMINI_API_KEY`.

```powershell
Invoke-RestMethod "$BASE/health"
Invoke-RestMethod "$BASE/health/db"
Invoke-RestMethod "$BASE/api/v1/ai/status"
```

---

## 4. Checklist Autentikasi, Membership & Rotasi Kode (Fase 1)

- [ ] **Auth guard negatif:** Request ke `/api/v1/journals` tanpa header `Authorization` → `401 Unauthorized`.
- [ ] **Token invalid:** Request dengan `Authorization: Bearer invalid-token` → `401 Unauthorized`.
- [ ] **`POST /api/v1/auth/bootstrap`** (Firebase ID Token valid)
  - Body: `{"company_name":"PT Aruna","admin_user_code":"ADM-001"}`
  - Ekspektasi: `201 Created`, mengembalikan `company`, `member` (`role: "admin"`, `status: "active"`), dan `initial_code`.
- [ ] **`POST /api/v1/members/join`** (kode salah)
  - Body: `{"company_id":"<COMP_ID>","access_code":"SALAH"}`
  - Ekspektasi: `403 Forbidden`.
- [ ] **`POST /api/v1/members/join`** (kode aktif valid)
  - Body: `{"company_id":"<COMP_ID>","access_code":"<INITIAL_CODE>","user_code":"STF-001"}`
  - Ekspektasi: `202 Accepted`, status `pending` (belum bisa akses endpoint keuangan: `403`).
- [ ] **`POST /api/v1/members/{uid}/approve`** (`admin`)
  - Body: `{"email":"staff@example.com","user_code":"STF-001","role":"staff","scopes":["sales"],"broadcast_opted_in":true}`
  - Ekspektasi: `200 OK`, status berubah jadi `active`, tercatat di `audit_logs` (`member.approve`).
- [ ] **`POST /api/v1/members/{uid}/approve`** oleh non-`admin` → `403 Forbidden`.
- [ ] **`POST /api/v1/codes/rotate-manual`** (`admin`)
  - Body: `{"company_name":"PT Aruna","recipients":["staff@example.com"]}`
  - Ekspektasi: `200 OK`, email terkirim via Resend dengan `Idempotency-Key`, tercatat di `code_rotation_logs` & `audit_logs` (`code.rotate_manual`).
- [ ] **`DELETE /api/v1/members/{uid}`** (`admin`)
  - Ekspektasi: `200 OK`, status `revoked`, `MemberCache` langsung di-_invalidate_, akses berikutnya dengan token user tersebut langsung `403 Forbidden` (tanpa menunggu TTL cache/rotasi kode), tercatat di `audit_logs` (`member.revoke`).

---

## 5. Checklist Core Ledger, Dual-Approval & Reversal (Fase 2)

> Prasyarat DB: pastikan ada minimal 1 `fiscal_periods` berstatus `open` dan 2 `accounts` (mis. Kas & Pendapatan) untuk `company_id` yang sama di Supabase PostgreSQL.

- [ ] **`POST /api/v1/journals`** (tidak seimbang) → `400 Bad Request`.
- [ ] **`POST /api/v1/journals`** (`admin` atau `staff`, seimbang)
  - Body:
    ```json
    {
      "period_id": "<OPEN_PERIOD_ID>",
      "journal_number": "JV-TEST-001",
      "entry_date": "2026-12-20T00:00:00Z",
      "description": "Penjualan tunai",
      "lines": [
        {
          "account_id": "<CASH_ACCOUNT_ID>",
          "debit": 100000,
          "credit": 0,
          "description": "Kas masuk"
        },
        {
          "account_id": "<REV_ACCOUNT_ID>",
          "debit": 0,
          "credit": 100000,
          "description": "Pendapatan"
        }
      ]
    }
    ```
  - Ekspektasi: `201 Created`, status `draft`, tercatat di `audit_logs` (`journal.create_draft`).
- [ ] **`POST /api/v1/journals`** oleh `supervisor` → `403 Forbidden`.
- [ ] **`GET /api/v1/journals`** (`admin` / `supervisor` / `staff`) → `200 OK`, hanya menampilkan jurnal milik `company_id` sendiri.
- [ ] **`POST /api/v1/journals/{id}/submit`** (`admin` / `staff`) → `200 OK`, status `pending_review`.
- [ ] **`POST /api/v1/journals/{id}/approve`** (veto `supervisor`)
  - Body: `{"decision":"rejected","reason":"Bukti kurang lengkap"}`
  - Ekspektasi: `200 OK`, status `rejected` (pastikan alasan kosong ditolak `400`).
- [ ] **Resubmit & Dual-Approval penuh**
  - Submit ulang → `pending_review`.
  - Approve `admin`: `{"decision":"approved"}` → status tetap `pending_review` (belum `posted`).
  - Approve `supervisor`: `{"decision":"approved"}` → status berubah menjadi `posted`.
- [ ] **`POST /api/v1/journals/{id}/reverse`** (oleh `staff`/`supervisor`) → `403 Forbidden`.
- [ ] **`POST /api/v1/journals/{id}/reverse`** (`admin`)
  - Body: `{"reversal_number":"JV-REV-001"}`
  - Ekspektasi: `201 Created`, membuat jurnal pembalik dengan debit/kredit tertukar, jurnal asal berstatus `reversed`.
- [ ] **Periode `locked`:** Mencoba membuat/posting jurnal di periode `locked` → ditolak trigger PostgreSQL (`trg_guard_journal_period`).

---

## 6. Checklist Sub-Ledger Master Data (Fase 2)

- [ ] **`POST /api/v1/parties`** (`admin` → `201`; `staff`/`supervisor` → `403`)
  - Body: `{"party_type":"customer","code":"CUST-001","name":"PT Maju","email":"ap@maju.id","tax_id":"01.234.567.8-999.000"}`
- [ ] **`GET /api/v1/parties?party_type=customer`** → `200 OK`.
- [ ] **`PATCH /api/v1/parties/{id}`** (`admin`) tanpa mengirim `is_active`
  - Body: `{"party_type":"both","name":"PT Maju Bersama"}`
  - Ekspektasi: `200 OK`, `is_active` tetap `true` dan `code` tetap `"CUST-001"`.
- [ ] **`POST /api/v1/dimensions`** (`admin` → `201`)
  - Body: `{"dimension_type":"department","code":"ENG","name":"Engineering"}`
- [ ] **`GET /api/v1/dimensions?dimension_type=department`** → `200 OK`.
- [ ] **`POST /api/v1/tax-codes`** (`admin` → `201`; `rate_bps` di luar `0..10000` → `400`)
  - Body: `{"code":"PPN11","name":"PPN 11%","rate_bps":1100,"is_inclusive":false}`
- [ ] **`GET /api/v1/tax-codes`** → `200 OK`.
- [ ] **`POST /api/v1/fx-rates`** (`admin` → `201`; `"0"`, `"-5"`, `"abc"` → `400`)
  - Body: `{"base_currency":"USD","quote_currency":"IDR","rate_numeric":"16250.500000","effective_date":"2026-12-20","source":"manual"}`
- [ ] **`GET /api/v1/fx-rates?base_currency=USD&quote_currency=IDR`** → `200 OK`.

---

## 7. Checklist Sub-Ledger AR/AP Documents & Attachments (Fase 2)

- [ ] **`POST /api/v1/documents`** oleh staff scope `sales` untuk `sales_invoice` → `201 Created`:
  ```json
  {
    "period_id": "<OPEN_PERIOD_ID>",
    "party_id": "<PARTY_ID>",
    "doc_type": "sales_invoice",
    "doc_number": "INV-001",
    "issue_date": "2026-12-01",
    "due_date": "2026-12-31",
    "currency": "IDR",
    "tax_amount": 11000,
    "lines": [
      {
        "account_id": "<REV_ACCOUNT_ID>",
        "description": "Jasa konsultasi",
        "quantity": "1",
        "unit_price": 100000,
        "line_total": 100000
      }
    ]
  }
  ```
  Pastikan `subtotal` = `100000`, `total_amount` = `111000`, `status` = `"draft"`.
- [ ] **Scope guard AR/AP:**
  - Staff scope `sales` akses `doc_type=purchase_bill` → `403 Forbidden`.
  - Staff scope `sales` panggil `GET /api/v1/documents` tanpa filter → hanya mengembalikan `sales_invoice` / `credit_note`.
  - Staff scope `assets` panggil `GET /api/v1/documents` → `403 Forbidden`.
- [ ] **`GET /api/v1/documents/{id}`** → `200 OK` (termasuk `lines`).
- [ ] **`PATCH /api/v1/documents/{id}/status`**
  - `draft` → `issued` → `200 OK`.
  - `void` → `issued` atau `paid` → `draft` → `400 Bad Request`.
  - Staff scope `sales` ubah status `purchase_bill` → `403 Forbidden`.
- [ ] **`POST /api/v1/attachments`**
  - `sha256_hash` bukan 64 hex → `400 Bad Request`.
  - `sha256_hash` valid (64 karakter hex) → `201 Created`, `content_type` default `"application/octet-stream"` bila kosong.
- [ ] **`GET /api/v1/attachments?entity_type=document&entity_id=<DOC_ID>`** → `200 OK`.

---

## 8. Checklist Treasury: Payments, Bank & Rekonsiliasi (Fase 2)

- [ ] **Scope guard:** Staff tanpa scope `treasury` akses `/api/v1/payments`, `/bank-accounts`, `/bank-transactions`, `/reconciliations` → `403 Forbidden`.
- [ ] **Supervisor guard:** `supervisor` bisa `GET` (`200 OK`), ditolak `POST` (`403 Forbidden`).
- [ ] **`POST /api/v1/payments`** (dengan auto _draft_ journal)
  ```json
  {
    "party_id": "<PARTY_ID>",
    "direction": "inbound",
    "payment_number": "PAY-001",
    "payment_date": "2026-12-20",
    "method": "bank_transfer",
    "amount": 111000,
    "currency": "IDR",
    "reference": "TRF-BCA-001",
    "create_journal_draft": true,
    "period_id": "<OPEN_PERIOD_ID>",
    "debit_account_id": "<CASH_ACCOUNT_ID>",
    "credit_account_id": "<AR_ACCOUNT_ID>"
  }
  ```
  Ekspektasi: `201 Created`, `journal_id` terisi & menunjuk ke jurnal `draft` bernomor `PAY-PAY-001` yang seimbang, tercatat di `audit_logs` (`payment.create`).
- [ ] **`POST /api/v1/payments/{id}/allocations`**
  - Alokasi melebihi sisa payment atau sisa dokumen → `400 Bad Request` (anti-_over-allocation_).
  - Alokasi parsial → dokumen berubah menjadi `partially_paid`.
  - Alokasi penuh → dokumen berubah menjadi `paid`.
- [ ] **`POST /api/v1/bank-accounts`** (`admin` / staff `treasury`)
  - Body: `{"account_id":"<CASH_ACCOUNT_ID>","bank_name":"BCA","account_number":"1234567890","account_holder":"PT Aruna","currency":"IDR"}`
  - Ekspektasi: `201 Created`.
- [ ] **`POST /api/v1/bank-transactions`** (`amount <= 0` → `400`; valid → `201 Created`, status `unmatched`)
  - Body: `{"bank_account_id":"<BANK_ACCOUNT_ID>","tx_date":"2026-12-20","external_ref":"MUT-01","description":"Transfer masuk","amount":111000,"direction":"credit"}`
- [ ] **`GET /api/v1/bank-transactions?bank_account_id=<BANK_ACCOUNT_ID>&status=unmatched`** → `200 OK`.
- [ ] **`POST /api/v1/reconciliations`**
  - Body: `{"bank_transaction_id":"<BANK_TX_ID>","journal_line_id":"<JOURNAL_LINE_ID>","matched_amount":111000}`
  - Ekspektasi: `201 Created`, status `bank_transaction` berubah jadi `matched`.
  - Mencocokkan ulang `bank_transaction` yang sudah `matched` → `400 Bad Request`.

---

## 9. Checklist Fixed Assets & Penyusutan (Fase 2)

- [ ] **Scope guard:** Staff tanpa scope `assets` akses `/api/v1/fixed-assets` → `403 Forbidden`.
- [ ] **Supervisor guard:** `supervisor` bisa `GET` (`200 OK`), ditolak `POST` (`403 Forbidden`).
- [ ] **`POST /api/v1/fixed-assets`** (`admin` / staff `assets`)
  - Body: `{"asset_account_id":"<ASSET_ACCT_ID>","expense_account_id":"<EXP_ACCT_ID>","accum_depr_account_id":"<ACCUM_ACCT_ID>","asset_code":"FA-001","name":"Laptop Engineering","acquisition_date":"2026-01-01","acquisition_cost":24000000,"salvage_value":0,"useful_life_months":24}`
  - Ekspektasi: `201 Created`, `method: "straight_line"`, `status: "active"`.
  - Validasi negatif: `acquisition_date` kosong atau `salvage_value > acquisition_cost` → `400 Bad Request`.
- [ ] **`POST /api/v1/fixed-assets/{id}/depreciations`** (otomatis _straight-line_ bila `amount` tidak dikirim / `0`)
  - Body: `{"period_id":"<OPEN_PERIOD_ID>","depreciation_date":"2026-12-31"}`
  - Ekspektasi: `201 Created`, `amount` otomatis `1000000` (`(24000000 - 0) / 24`), tercatat di `audit_logs` (`depreciation.record`).
- [ ] **`GET /api/v1/fixed-assets/{id}/depreciations`** → `200 OK`.

---

## 10. Checklist Cashflow, AI Auditor, Chat & 1Q Forecast (Fase 3)

> Guard seluruh endpoint di bagian ini: hanya `admin` dan `supervisor` (`staff` → `403 Forbidden`).

- [ ] **`GET /api/v1/cashflow/quarterly?period_id=<PERIOD_ID>`**
  - Ekspektasi: `200 OK`, berisi `opening_cash`, `cash_inflow`, `cash_outflow`, `net_cashflow`, `closing_cash`, `transaction_ids`, dan `data_sha256` yang deterministik (2x panggil → `data_sha256` identik).
  - Tanpa `period_id` → `400 Bad Request`.
- [ ] **`POST /api/v1/audits/run`**
  - Body: `{"period_id":"<PERIOD_ID>"}`
  - Ekspektasi: `201 Created`, berisi `run` (`rule_version`, `rules_sha256`, `data_sha256`) dan `findings` yang telah lolos verifikasi `verifier.go`, tercatat di `audit_logs` (`audit.run`).
- [ ] **`GET /api/v1/audits/runs?period_id=<PERIOD_ID>`** → `200 OK`.
- [ ] **`GET /api/v1/audits/runs/{run_id}`** → `200 OK` (detail `run` + `findings`).
- [ ] **`GET /api/v1/audits/findings?severity=&category=&status=`** → `200 OK`.
- [ ] **`PATCH /api/v1/audits/findings/{finding_id}`**
  - Body valid: `{"status":"acknowledged","reviewer_note":"Sedang diverifikasi"}` (`open` | `acknowledged` | `resolved` | `false_positive`) → `200 OK`, tercatat di `audit_logs` (`audit.finding_update`).
  - Status tidak valid (`"bogus"`) → `400 Bad Request`.
- [ ] **`POST /api/v1/ai/chat`**
  - Body: `{"run_id":"<RUN_ID>","question":"Ringkas temuan utama"}` (atau pakai `period_id`)
  - Ekspektasi: `200 OK`, jawaban _read-only_ menyertakan `rules_version`.
  - `question` kosong → `400 Bad Request`.
- [ ] **`POST /api/v1/forecasts/1q`**
  - Body: `{"period_id":"<PERIOD_ID>","horizon_days":90,"opening_cash":"100000.00","scheduled_ar":"50000.00","scheduled_ap":"30000.00","fixed_opex":"20000.00"}`
  - Ekspektasi: `201 Created`, `is_estimate: true`, 3 skenario (`conservative`, `base`, `optimistic`), `data_sha256` & `rules_sha256`, tercatat di `audit_logs` (`forecast.create_1q`).
  - Nominal invalid (mis. `"abc"`) → `400 Bad Request`.
- [ ] **`GET /api/v1/forecasts/{id}`** → `200 OK` (ambil kembali proyeksi sesuai `company_id`).

---

## 11. Verifikasi Akhir Keamanan & Audit Trail

- [ ] Pastikan `audit_logs` di Supabase PostgreSQL merekam aksi mutasi (`member.approve`, `member.revoke`, `code.rotate_manual`, `journal.*`, `party.*`, `dimension.create`, `tax_code.create`, `fx_rate.create`, `document.*`, `attachment.create`, `payment.*`, `bank_account.create`, `bank_transaction.import`, `reconciliation.match`, `fixed_asset.create`, `depreciation.record`, `audit.run`, `audit.finding_update`, `forecast.create_1q`).
- [ ] Pastikan user dari `company_id` berbeda **tidak bisa** membaca atau mengubah data tenant lain (`404`/`[]`).
- [ ] Pastikan tidak ada secret (`.env`, `secrets/firebase-service-account.json`, `GEMINI_API_KEY`, `RESEND_API_KEY`, `CODE_PEPPER`) yang ikut ter-commit ke Git.
