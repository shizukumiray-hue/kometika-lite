package instagram

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
)

// Provider fsave.io: halaman hasilnya disisipkan sebagai innerHTML yang
// di-encode oleh sebuah unpacker JS (eval(function(h,u,n,t,e,r){...}(...))).
// Alur di sini meniru cara scraper JS aslinya:
//  1. POST url ke action.php
//  2. buka unpacker -> string JS berisi document.getElementById(...)
//  3. ambil isi innerHTML (HTML hasil)
//  4. parsing tabel unduhan dengan goquery

const (
	fsaveEndpoint = "https://fsave.io/action.php?lang=en"
	fsaveMarker   = `getElementById("download-section").innerHTML = "`
)

var (
	// fsaveArgsRe menangkap argumen unpacker: payload, u, charset, offset, base, r.
	fsaveArgsRe = regexp.MustCompile(`}\(\s*"([^"]+)"\s*,\s*(\d+)\s*,\s*"([^"]+)"\s*,\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*\)\)`)
	fsaveURLRe  = regexp.MustCompile(`https?://[^'"\s)]+`)
)

// unpackFSaveScript membuka payload unpacker menjadi string asli.
// Algoritmanya sama dengan JS aslinya: tiap potongan dipisah karakter
// charset[base], lalu dibaca sebagai bilangan basis `base` memakai indeks
// karakter di charset, dikurangi offset, lalu dijadikan karakter.
func unpackFSaveScript(src string) (string, error) {
	m := fsaveArgsRe.FindStringSubmatch(src)
	if len(m) != 7 {
		return "", fmt.Errorf("unpacker fsave tidak ditemukan")
	}

	payload, charset := m[1], m[3]
	offset, err := strconv.Atoi(m[4])
	if err != nil {
		return "", fmt.Errorf("offset unpacker tidak valid: %w", err)
	}
	base, err := strconv.Atoi(m[5])
	if err != nil || base <= 0 || base >= len(charset) {
		return "", fmt.Errorf("basis unpacker tidak valid: %s", m[5])
	}

	delim := charset[base]
	var out []byte

	for _, seg := range strings.Split(payload, string(delim)) {
		if seg == "" {
			continue
		}

		val := int64(0)
		mult := int64(1)
		for i := len(seg) - 1; i >= 0; i-- {
			if idx := strings.IndexByte(charset, seg[i]); idx >= 0 {
				val += int64(idx) * mult
			}
			mult *= int64(base)
		}

		code := val - int64(offset)
		switch {
		case code < 0:
			// Tidak terjadi pada respons normal; dariCharCode JS akan wrap.
			continue
		case code <= 0xFF:
			// Nilai <= 255 adalah byte UTF-8; menyimpannya apa adanya
			// setara dengan decodeURIComponent(escape(...)) pada JS.
			out = append(out, byte(code))
		case code <= utf8.MaxRune:
			out = utf8.AppendRune(out, rune(code))
		}
	}

	return string(out), nil
}

// extractFSaveInnerHTML mengambil isi string JS setelah marker, menghormati
// escape (\", \/, \\, \n, \uXXXX) dan berhenti pada kutip penutup.
func extractFSaveInnerHTML(decoded string) string {
	i := strings.Index(decoded, fsaveMarker)
	if i < 0 {
		return ""
	}
	s := decoded[i+len(fsaveMarker):]

	var b strings.Builder
	for j := 0; j < len(s); j++ {
		c := s[j]
		if c == '\\' && j+1 < len(s) {
			j++
			switch s[j] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				if j+4 < len(s) {
					if v, err := strconv.ParseUint(s[j+1:j+5], 16, 32); err == nil {
						b.WriteRune(rune(v))
						j += 4
						continue
					}
				}
				b.WriteByte('u')
			default:
				// \" -> ", \/ -> /, \\ -> \
				b.WriteByte(s[j])
			}
			continue
		}
		if c == '"' {
			break
		}
		b.WriteByte(c)
	}
	return b.String()
}

// fetchFSaveHTML melakukan POST ke fsave.io dan mengembalikan body mentah.
func fetchFSaveHTML(instaURL string) (string, error) {
	form := url.Values{}
	form.Set("url", instaURL)

	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequest(http.MethodPost, fsaveEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("gagal buat request fsave: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.9")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://fsave.io")
	req.Header.Set("Referer", "https://fsave.io")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/103.0.0.0 Safari/537.36")

	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request fsave gagal: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("gagal baca response fsave: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fsave status code %d", res.StatusCode)
	}
	return string(body), nil
}

// normalizeFSaveLink memastikan nilai href/onclick menjadi URL http(s).
func normalizeFSaveLink(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http") {
		return raw
	}
	return fsaveURLRe.FindString(raw)
}

// FetchInstagramFSave mengambil media Instagram lewat fsave.io.
func FetchInstagramFSave(instaURL string) (*UniversalInstagramData, error) {
	body, err := fetchFSaveHTML(instaURL)
	if err != nil {
		return nil, err
	}

	decoded, err := unpackFSaveScript(body)
	if err != nil {
		return nil, err
	}

	html := extractFSaveInnerHTML(decoded)
	if html == "" {
		return nil, fmt.Errorf("fsave: tidak ada blok download-section")
	}

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		return nil, fmt.Errorf("fsave: gagal parsing HTML: %w", err)
	}

	result := &UniversalInstagramData{
		ID: generateIDFromURL(instaURL),
	}

	// Thumbnail ada di article.media > figure > img.
	result.CoverURL = doc.Find(`article.media > figure img`).AttrOr("src", "")
	if result.CoverURL == "" {
		result.CoverURL = doc.Find(`article.media img`).First().AttrOr("src", "")
	}

	var link720, link360, firstLink string
	doc.Find("tbody > tr").Each(func(_ int, row *goquery.Selection) {
		tds := row.Find("td")
		if tds.Length() == 0 {
			return
		}

		label := strings.ToLower(strings.TrimSpace(tds.Eq(0).Text()))

		raw := ""
		if tds.Length() >= 3 {
			raw = tds.Eq(2).Find("a").AttrOr("href", "")
			if raw == "" {
				raw = tds.Eq(2).Find("button").AttrOr("onclick", "")
			}
		}
		if raw == "" {
			raw = row.Find("a").AttrOr("href", "")
		}

		link := normalizeFSaveLink(raw)
		if link == "" || strings.Contains(link, "get_progressApi") {
			return
		}

		if firstLink == "" {
			firstLink = link
		}
		switch {
		case strings.Contains(label, "720") && link720 == "":
			link720 = link
		case strings.Contains(label, "360") && link360 == "":
			link360 = link
		}
	})

	switch {
	case link720 != "":
		result.VideoURL = link720
	case link360 != "":
		result.VideoURL = link360
	default:
		result.VideoURL = firstLink
	}

	if result.VideoURL == "" {
		return nil, fmt.Errorf("fsave: tidak ada link unduhan (media mungkin privat atau dihapus)")
	}
	return result, nil
}
