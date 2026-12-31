# Provider AI Aruna

Gemini tetap menjadi bawaan. Pilihan server berlaku untuk audit, chat, proyeksi, dan AI Agent. Ubah konfigurasi lingkungan backend lalu restart/deploy.

```env
AI_PROVIDER=openai
AI_PROVIDER_MODEL=gpt-4o-mini
AI_API_KEY=<key-provider>
```

Provider yang tersedia adalah `gemini`, `openai`, `anthropic`, `groq`, dan `openrouter`. Untuk Gemini gunakan `GEMINI_API_KEY` dan `AI_MODEL` seperti sebelumnya. Untuk provider lain, isi `AI_API_KEY` dan `AI_PROVIDER_MODEL` dengan ID model yang tersedia pada akun provider dan mendukung tool calling.

Contoh ID model Groq adalah `llama-3.3-70b-versatile`. Untuk Anthropic dan OpenRouter pilih ID model dari katalog masing-masing. OpenRouter meneruskan permintaan ke penyedia model yang dipilih.

Pengaturan BYOK Gemini yang sudah ada tetap tersedia saat provider server Gemini. Provider lain memakai key server. Halaman pengaturan menampilkan provider dan model server. Key tidak dikirim ke antarmuka.

Pengujian adaptor menggunakan server HTTP simulasi. Uji API nyata memerlukan key, akses jaringan dan kuota provider. Permintaan dapat dikenakan biaya dan mengirim konteks audit ke provider yang dipilih. Gunakan data sintetis untuk demo.

Dokumentasi API
- https://platform.openai.com/docs/guides/function-calling
- https://docs.anthropic.com/en/docs/build-with-claude/tool-use
- https://console.groq.com/docs/tool-use/overview
- https://openrouter.ai/docs/guides/features/tool-calling
