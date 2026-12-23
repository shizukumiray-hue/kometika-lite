# urlprobe

Pelengkap `cmd/apitest`. Kalau `apitest` hanya melaporkan **jumlah** media dari
tiap provider, `urlprobe` menampilkan **URL media** yang dihasilkan lalu
memeriksa **header respons**-nya untuk mendeteksi Cloudflare challenge
(`Cf-Mitigated: challenge`, halaman "Just a moment", status 403/503, dst).

URL halaman di-resolve lewat orchestrator fallback platform terkait (provider
asli), jadi yang diprobe adalah URL video/audio/foto/thumbnail yang benar-benar
dipakai bot.

## Cara pakai

```bash
# satu URL halaman, media dibatasi 3 per jenis
go run ./cmd/urlprobe -url "https://vm.tiktok.com/ZSG35NwEj/"

# Instagram, hanya 2 foto/2 video yang diprobe
go run ./cmd/urlprobe -platform instagram -max 2 -url "https://www.instagram.com/reel/XXXX/"

# tanpa httpcloak, hanya net/http biasa
go run ./cmd/urlprobe -cloak=false -url "https://www.facebook.com/share/r/1ErswQZ4jy/"
```

## Flag

| Flag | Arti |
|---|---|
| `-url` | URL halaman yang diuji (bisa diulang, wajib) |
| `-platform` | `tiktok`, `instagram`, `facebook`, `twitter` (kosong = ditebak dari domain) |
| `-max` | maksimal URL diprobe per jenis media (default `3`) |
| `-timeout` | batas waktu per permintaan (default `25s`) |
| `-cloak` | probe juga dengan httpcloak (default `true`) |

## Membaca hasil

Setiap URL diprobe dua kali:

- `plain` — `net/http` biasa, User-Agent browser umum.
- `cloak` — `httpcloak` preset `chrome-144`, client yang dipakai bot saat
  mengunduh media (`internal/api/api_stream_down.go`).

Kolom yang dicetak: `status`, `ct` (Content-Type), `len`, `server`, `cf-ray`,
`cf-mitigated`, `cf-cache`, `loc` (Location), `proto`.

Keputusan (`=>`):

| Verdict | Arti |
|---|---|
| `MEDIA OK` | body berupa media (video/audio/gambar) dan status 200/206 |
| `MEDIA OK (206, ct generik)` | server membalas 206 walau Content-Type generik (umum untuk video/audio) |
| `CF CHALLENGE` | `Cf-Mitigated: challenge` atau body berisi halaman challenge Cloudflare |
| `REDIRECT ke ...` | 3xx, ikuti `Location` |
| `DITOLAK` | 403/503/429 (terutama bila `via Cloudflare`) |
| `LAIN` | status lain, perlu dilihat manual |

Catatan: `(via Cloudflare)` hanya berarti respons melewati edge Cloudflare
(ada `Cf-Ray`/`Server: cloudflare`), **bukan** tanda challenge.
