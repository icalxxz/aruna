# GDGoC_BE — aruna.org Backend

Backend service berbasis **Golang** untuk platform **aruna.org** (buku besar *double-entry* dengan Supabase/PostgreSQL, autentikasi Firebase, dan fitur pendukung lainnya).

> Status saat ini: tahap awal (dokumentasi arsitektur + contoh awal CRUD Supabase di `cmd/api/main.go`).

## Struktur Folder

```text
.
├── cmd/
│   └── api/
│       └── main.go          # Entry point aplikasi (contoh CRUD Supabase)
├── doc/
│   ├── AFD.md               # Application Flow Document
│   ├── BSD.md               # Backend System Design
│   ├── PRD.md               # Product Requirements Document
│   └── TRD.md               # Technical Requirements Document
├── internal/
│   ├── config/
│   ├── controllers/
│   ├── middleware/
│   ├── migrations/
│   ├── models/
│   ├── repositories/
│   ├── routes/
│   ├── services/
│   └── utils/
├── .env.example             # Template environment variable
├── .gitignore
├── go.mod
└── go.sum
```

## Prasyarat

- **Go** `1.25.5` atau versi yang kompatibel
- Akun & project **Supabase** (untuk `SUPABASE_URL` dan `SUPABASE_KEY`)

## Cara Menjalankan

1. **Clone repository**
   ```bash
   git clone <url-repo-github-kamu>
   cd GDGoC_BE
   ```

2. **Siapkan environment variable**
   Salin `.env.example` menjadi `.env`, lalu isi nilainya:
   ```bash
   cp .env.example .env
   ```
   ```env
   SUPABASE_URL=https://your-project-id.supabase.co
   SUPABASE_KEY=your-supabase-anon-or-publishable-key
   ```

3. **Install dependencies**
   ```bash
   go mod tidy
   ```

4. **Jalankan aplikasi**
   ```bash
   go run ./cmd/api
   ```

## Dokumentasi

Dokumen desain dan kebutuhan sistem tersedia di folder [`doc/`](./doc/):
- [PRD.md](./doc/PRD.md) — Product Requirements Document
- [TRD.md](./doc/TRD.md) — Technical Requirements Document
- [BSD.md](./doc/BSD.md) — Backend System Design
- [AFD.md](./doc/AFD.md) — Application Flow Document
