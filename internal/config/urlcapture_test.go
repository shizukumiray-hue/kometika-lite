package config

import (
	"testing"

	"github.com/gotd/td/tg"
)

func TestTextRangeUTF16(t *testing.T) {
	// "😀" = 2 code unit UTF-16, 4 byte UTF-8. Offset entity dihitung
	// dalam code unit, jadi setelah emoji semua offset "bergeser".
	text := "😀 halo https://t.co/abc"

	// "halo" mulai di code unit 3 (emoji=2 + spasi=1).
	if got, ok := TextRange(text, 3, 4); !ok || got != "halo" {
		t.Fatalf("TextRange(halo) = %q, %v; mau \"halo\", true", got, ok)
	}

	// URL dihitung dari code unit 8.
	if got, ok := TextRange(text, 8, len("https://t.co/abc")); !ok || got != "https://t.co/abc" {
		t.Fatalf("TextRange(url) = %q, %v", got, ok)
	}

	// Slice yang berakhir tepat di ujung teks harus valid.
	if got, ok := TextRange(text, 3, len("halo https://t.co/abc")); !ok || got != "halo https://t.co/abc" {
		t.Fatalf("TextRange(sampai akhir) = %q, %v", got, ok)
	}

	// Offset di luar teks harus ditolak, bukan panic.
	if _, ok := TextRange(text, 500, 3); ok {
		t.Fatal("offset di luar teks harus return ok=false")
	}
	if _, ok := TextRange(text, -1, 3); ok {
		t.Fatal("offset negatif harus return ok=false")
	}
	if _, ok := TextRange(text, 0, 0); ok {
		t.Fatal("length nol harus return ok=false")
	}
}

func TestExtractURLsDariEntity(t *testing.T) {
	text := "ini linknya https://vt.tiktok.com/ZSabc123/"
	entities := []tg.MessageEntityClass{
		&tg.MessageEntityURL{Offset: len("ini linknya "), Length: len("https://vt.tiktok.com/ZSabc123/")},
	}

	got := ExtractURLs(text, entities)
	if len(got) != 1 || got[0] != "https://vt.tiktok.com/ZSabc123/" {
		t.Fatalf("ExtractURLs = %v", got)
	}
}

func TestExtractURLsDariTextURL(t *testing.T) {
	// User menulis "klik di sini" tapi menempel link tersembunyi.
	text := "klik di sini"
	entities := []tg.MessageEntityClass{
		&tg.MessageEntityTextURL{Offset: 0, Length: len(text), URL: "https://www.instagram.com/reel/ABC123/"},
	}

	got := ExtractURLs(text, entities)
	if len(got) != 1 || got[0] != "https://www.instagram.com/reel/ABC123/" {
		t.Fatalf("ExtractURLs = %v", got)
	}
}

func TestExtractURLsTanpaEntity(t *testing.T) {
	text := "tolong unduh https://www.tiktok.com/@user/video/123 dan https://www.instagram.com/reel/XYZ/ ya"
	got := ExtractURLs(text, nil)
	if len(got) != 2 {
		t.Fatalf("harus dapat 2 URL, dapat %d: %v", len(got), got)
	}
	if got[0] != "https://www.tiktok.com/@user/video/123" {
		t.Fatalf("URL pertama salah: %q", got[0])
	}
	if got[1] != "https://www.instagram.com/reel/XYZ/" {
		t.Fatalf("URL kedua salah: %q", got[1])
	}
}

func TestExtractURLsBuangTandaBaca(t *testing.T) {
	text := "ambil ini (https://vt.tiktok.com/ZSabc/) dulu, lalu kirim."
	got := ExtractURLs(text, nil)
	if len(got) != 1 || got[0] != "https://vt.tiktok.com/ZSabc/" {
		t.Fatalf("ExtractURLs = %v, mau tanpa tanda baca penutup", got)
	}
}

func TestExtractURLsDomainTelanjang(t *testing.T) {
	got := ExtractURLs("unduh vt.tiktok.com/ZSabc123 dong", nil)
	if len(got) != 1 || got[0] != "https://vt.tiktok.com/ZSabc123" {
		t.Fatalf("ExtractURLs = %v", got)
	}
}

func TestExtractURLsDedupeDanBatas(t *testing.T) {
	text := "https://t.co/a https://t.co/a https://t.co/b https://t.co/c https://t.co/d"
	got := ExtractURLs(text, nil)
	if len(got) != MaxURLsPerMessage {
		t.Fatalf("harus dibatasi %d URL, dapat %d: %v", MaxURLsPerMessage, len(got), got)
	}
}

func TestExtractSupportedURLsFilter(t *testing.T) {
	text := "https://example.com/halo dan https://www.facebook.com/reel/123"
	got := ExtractSupportedURLs(text, nil)
	if len(got) != 1 || got[0] != "https://www.facebook.com/reel/123" {
		t.Fatalf("ExtractSupportedURLs = %v", got)
	}
}

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"  https://t.co/x  ":               "https://t.co/x",
		"www.tiktok.com/@a/video/1":        "https://www.tiktok.com/@a/video/1",
		"vt.tiktok.com/ZSabc":              "https://vt.tiktok.com/ZSabc",
		"https://t.co/x,":                  "https://t.co/x",
		"https://t.co/x).":                 "https://t.co/x",
		"mailto:admin@tiktok.com":          "",
		"javascript:alert(1)":              "",
		"":                                 "",
		"https://www.tiktok.com/x?a=1&b=2": "https://www.tiktok.com/x?a=1&b=2",
	}
	for input, want := range cases {
		if got := NormalizeURL(input); got != want {
			t.Fatalf("NormalizeURL(%q) = %q, mau %q", input, got, want)
		}
	}
}

func TestDomainMatchTidakFalsePositive(t *testing.T) {
	trueCases := []string{
		"https://www.tiktok.com/@a/video/1",
		"https://vt.tiktok.com/ZSabc/",
		"https://vm.tiktok.com/ZSabc/",
		"https://tiktok.com/@a/video/1",
		"https://www.instagram.com/reel/abc/",
		"https://instagr.am/p/abc/",
		"https://fb.watch/abc/",
		"https://x.com/user/status/1",
		"https://t.co/abc",
		"https://www.terabox.com/s/abc",
		"https://1024tera.com/s/abc",
		"https://www.mediafire.com/file/abc",
	}
	for _, u := range trueCases {
		if !IsSupportedURL(u) {
			t.Fatalf("%q seharusnya didukung", u)
		}
	}

	falseCases := []string{
		"https://evil.com/?next=https://www.tiktok.com/@a/video/1",
		"https://evil.com/tiktok.com",
		"https://tiktok.com.evil.net/@a/video/1",
		"https://nottiktok.com/@a/video/1",
		"https://example.com",
		"halo apa kabar",
		"",
	}
	for _, u := range falseCases {
		if IsSupportedURL(u) {
			t.Fatalf("%q tidak boleh dianggap link platform", u)
		}
	}
}

func TestDetectPlatform(t *testing.T) {
	cases := map[string]string{
		"https://vt.tiktok.com/ZSabc/":        "tiktok",
		"https://www.instagram.com/reel/abc/": "instagram",
		"https://fb.watch/abc/":               "facebook",
		"https://x.com/u/status/1":            "twitter",
		"https://www.terabox.com/s/abc":       "terabox",
		"https://www.mediafire.com/file/abc":  "mediafire",
		"https://example.com":                 "",
	}
	for input, want := range cases {
		if got := DetectPlatform(input); got != want {
			t.Fatalf("DetectPlatform(%q) = %q, mau %q", input, got, want)
		}
	}
}
