# apitest

Tool terpisah untuk menguji API downloader media yang dipakai bot: **TikTok,
Instagram, Facebook, dan X (Twitter)**. Setiap provider diuji satu per satu
(memakai fungsi asli dari `internal/api/...`) sehingga ketahuan provider mana
yang masih aktif, mana yang lambat, dan mana yang perlu diperbaiki.

## Cara pakai

```bash
# uji semua platform dengan satu URL contoh per platform
go run ./cmd/apitest

# hanya Instagram, semua URL contoh (foto + reel)
go run ./cmd/apitest -platform instagram -all-urls

# satu provider saja dengan URL sendiri
go run ./cmd/apitest -platform tiktok -only tikwm -url "https://vm.tiktok.com/ZS9FJ5sVrpjmf-NqpNj/"

# hasil JSON untuk laporan / perbandingan antar waktu
go run ./cmd/apitest -platform all -json > hasil.json

# provider lambat dipotong lebih cepat
go run ./cmd/apitest -timeout 20s
```

## Flag

| Flag | Arti |
|---|---|
| `-platform` | `all` atau daftar dipisah koma: `tiktok,instagram,facebook,twitter` |
| `-url` | URL uji, bisa diulang; menimpa URL contoh untuk platform terkait |
| `-all-urls` | uji semua URL contoh, bukan hanya URL pertama per platform |
| `-only` | filter nama provider (substring, dipisah koma), mis. `-only fastdl,fsave` |
| `-timeout` | batas waktu per provider (default `45s`) |
| `-json` | keluarkan hasil sebagai JSON |

## Membaca hasil

| Status | Arti |
|---|---|
| `PASS` | API merespons dan mengembalikan media |
| `FAIL` | Error dari API, atau API merespons tetapi tidak ada media |
| `TIMEOUT` | Melebihi `-timeout` (API menggantung) |
| `SKIP` | Provider tidak relevan dengan URL, mis. provider story tanpa URL `/stories/` |

Kolom `MEDIA` adalah jumlah media yang ditemukan (video/audio/gambar), kolom
`DETAIL` menjelaskan isinya (`video`, `audio`, `img=3`, `cover`, dst).

## Catatan

- URL contoh diambil dari catatan `/home/daisy/mayumi/FolData/URL.md` (lihat
  `samples.go`). Kalau catatan itu berubah, perbarui daftar di sana.
- Provider yang sama dengan orchestrator `Fetch*WithFallback` juga diuji sebagai
  baris `fallback (orchestrator)`, jadi bisa dibandingkan dengan hasil per provider.
- Provider yang melebihi timeout tidak bisa dibatalkan (kebanyakan tidak menerima
  `context`), jadi goroutine-nya dibiarkan selesai sendiri; tool tetap lanjut dan
  proses berhenti setelah semua tes selesai.
- Circuit breaker di package fallback bersifat per-proses, jadi hasil selalu
  dimulai dari keadaan bersih setiap kali tool dijalankan.
