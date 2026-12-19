package config

// File ini bertugas "menangkap URL" dari pesan Telegram dengan benar.
//
// Masalah pada versi lama:
//  1. main.go hanya memakai `msg.Message` mentah lalu mencocokkan domain dengan
//     `strings.Contains`, sehingga:
//     - link yang di-preview Telegram (text_url) tidak terbaca isinya,
//     - teks seadanya seperti "cek di tiktok.com aja" gagal,
//     - sebaliknya "https://evil.com/?x=terabox.com" dianggap link Terabox
//       (false positive berbahaya: bot jadi mengunduh URL yang salah).
//  2. Offset entity Telegram bersatuan UTF-16, bukan byte (lihat text_utf16.go).
//  3. Satu pesan bisa berisi beberapa link, tapi hanya link pertama/terakhir
//     yang diproses (atau justru seluruh teks dikirim sebagai URL).
//
// Alur yang dipakai sekarang (berlapis, dari paling akurat):
//  1. entity `messageEntityUrl`      -> potongan teks yang memang URL
//  2. entity `messageEntityTextUrl`  -> URL tersembunyi di balik teks
//  3. regex `http(s)://...` / `www....`
//  4. regex domain telanjang (`vt.tiktok.com/xxxx`) untuk user yang malas
//     mengetik skema.
//
// Semua hasil dinormalisasi lalu divalidasi lewat url.Parse.

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/gotd/td/tg"
)

const (
	// MaxURLsPerMessage membatasi jumlah link yang diproses dari satu pesan,
	// supaya satu pesan spam berisi 50 link tidak membanjiri worker pool.
	MaxURLsPerMessage = 3

	// defaultScheme dipakai saat user menulis domain tanpa skema.
	defaultScheme = "https://"
)

// urlRegexp menangkap URL yang sudah punya skema atau diawali "www.".
var urlRegexp = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>"']+`)

// bareDomainRegexp menangkap domain tanpa skema, mis.
// "vt.tiktok.com/ZSabc123/" atau "www.instagram.com/reel/xyz".
var bareDomainRegexp = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}(?:/[^\s<>"']*)?`)

// schemeRegexp mendeteksi skema apa pun (http:, mailto:, tg:, javascript:).
// Dipakai untuk menolak kandidat berskema non-http sebelum skema ditambahkan.
var schemeRegexp = regexp.MustCompile(`^[a-z][a-z0-9+.\-]*:`)

// trailingJunk adalah karakter tanda baca yang sering menempel di akhir URL
// ketika user menulis kalimat: "link: https://tiktok.com/x, makasih"
const trailingJunk = `.,;:!?)]}>"'`

// ExtractURLs mengambil seluruh URL yang layak dari sebuah pesan.
//
// entities boleh nil (mis. saat dipanggil dari callback), maka jalur regex yang
// dipakai. Hasil sudah:
//   - dinormalisasi (skema ditambahkan bila perlu),
//   - unik (duplikat dibuang, case-insensitive),
//   - dibatasi MaxURLsPerMessage.
func ExtractURLs(text string, entities []tg.MessageEntityClass) []string {
	var raw []string

	for _, entity := range entities {
		switch e := entity.(type) {
		case *tg.MessageEntityURL:
			if part, ok := TextRange(text, e.Offset, e.Length); ok {
				raw = append(raw, part)
			}
		case *tg.MessageEntityTextURL:
			if e.URL != "" {
				raw = append(raw, e.URL)
			}
		}
	}

	if len(raw) == 0 {
		raw = urlRegexp.FindAllString(text, -1)
	}
	if len(raw) == 0 {
		raw = bareDomainRegexp.FindAllString(text, -1)
	}

	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, candidate := range raw {
		normalized := NormalizeURL(candidate)
		if normalized == "" {
			continue
		}
		key := strings.ToLower(normalized)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, normalized)
		if len(out) >= MaxURLsPerMessage {
			break
		}
	}
	return out
}

// ExtractSupportedURLs sama seperti ExtractURLs, tetapi hanya mengembalikan URL
// yang platformnya dikenali (TikTok/IG/FB/X/TeraBox/MediaFire). Dipakai supaya
// teks biasa atau domain asing tidak pernah masuk ke handler unduhan.
func ExtractSupportedURLs(text string, entities []tg.MessageEntityClass) []string {
	urls := ExtractURLs(text, entities)
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		if DetectPlatform(u) != "" {
			out = append(out, u)
		}
	}
	return out
}

// FirstSupportedURL mengembalikan URL pertama yang dikenali, atau "" bila tidak
// ada. Berguna untuk perintah /dl yang cuma butuh satu link.
func FirstSupportedURL(text string, entities []tg.MessageEntityClass) string {
	urls := ExtractSupportedURLs(text, entities)
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

// NormalizeURL merapikan URL hasil ketikan user dan memvalidasinya.
//
// Return "" jika kandidat tidak bisa dijadikan URL http(s) yang valid.
func NormalizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, `"'<>`)
	s = trimTrailingJunk(s)
	if s == "" {
		return ""
	}

	lower := strings.ToLower(s)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		// Tolak skema lain (mailto:, tg:, javascript:, data:) supaya tidak
		// berubah menjadi "https://mailto:..." yang tetap valid secara URL.
		if schemeRegexp.MatchString(lower) {
			return ""
		}
		s = defaultScheme + s
	}

	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "" // tolak mailto:, tg:, javascript:, dsb.
	}
	if u.Hostname() == "" {
		return ""
	}
	return u.String()
}

// trimTrailingJunk memotong tanda baca penutup yang terbawa dari kalimat.
func trimTrailingJunk(s string) string {
	for len(s) > 0 && strings.ContainsRune(trailingJunk, rune(s[len(s)-1])) {
		s = s[:len(s)-1]
	}
	return s
}

// hostOf mengembalikan hostname lowercase tanpa port dan tanpa titik akhir.
func hostOf(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = defaultScheme + s
	}

	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimSuffix(host, ".")
	return host
}
