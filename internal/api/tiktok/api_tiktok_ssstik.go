package tiktok

// Provider Ssstik (https://ssstik.io) untuk TikTok.
//
// Alur mengikuti ssstik.js versi terbaru:
//  1. GET halaman /id untuk mengambil cookie dan token JS `s_tt`.
//  2. POST URL TikTok ke /abc?url=dl (form id, locale, tt) dengan header hx-*.
//  3. Halaman hasil berisi link video tanpa watermark (tikcdn), audio, poster,
//     avatar, caption, durasi, dan tombol HD.
//  4. Tombol HD butuh satu request tambahan; URL HD dikirim lewat header
//     `hx-redirect` pada response.
//
// Semua tahap bisa gagal karena ssstik sering mengganti skema; karena itu
// setiap request dicoba dua kali dan hasil kosong memicu token baru.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	ssstikSite     = "https://ssstik.io"
	ssstikLang     = "id"
	tiktokUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	tiktokHTTPTime = 60 * time.Second
)

var (
	ssstikTokenRe             = regexp.MustCompile(`s_tt\s*=\s*'([^']+)'`)
	ssstikVideoRe             = regexp.MustCompile(`tikcdn\.io/ssstik/\d+\?`)
	ssstikPreviewRe           = regexp.MustCompile(`ssrPreview\('([^']+)'\)`)
	cssURLRe                  = regexp.MustCompile(`url\(\s*['"]?([^'")]+)`)
	tiktokFullURLRe           = regexp.MustCompile(`tiktok\.com/@[^/]+/(?:video|photo)/\d+`)
	tiktokIDRe                = regexp.MustCompile(`/(?:video|photo)/(\d+)`)
	tiktokHandleRe            = regexp.MustCompile(`tiktok\.com/@([^/?]+)`)
	tiktokCanonicalRe         = regexp.MustCompile(`"canonical":"(https:\\u002F\\u002Fwww\.tiktok\.com\\u002F@[^"]+\\u002F(?:video|photo)\\u002F\d+)"`)
	tiktokCanonicalHTMLLinkRe = regexp.MustCompile(`(?i)<link[^>]*rel=["']canonical["'][^>]*href=["']([^"']+)["']`)
)

// ssstikResult adalah data mentah hasil parsing halaman ssstik.
type ssstikResult struct {
	URL          string
	Title        string
	Caption      string
	Author       string
	Creator      string
	Thumbnail    string
	Duration     string
	Video        string
	VideoPreview string
	VideoHD      string
	Audio        string
	HDRequest    string
	HDToken      string
	Photos       []string
}

func (r *ssstikResult) empty() bool {
	return r.Video == "" && r.Audio == "" && r.Thumbnail == "" && len(r.Photos) == 0
}

// ssstikClient menyimpan cookie jar agar token dan sesi tetap konsisten.
type ssstikClient struct {
	http *http.Client
	lang string
}

func newSsstikClient() *ssstikClient {
	jar, _ := cookiejar.New(nil)
	return &ssstikClient{
		http: &http.Client{Jar: jar, Timeout: tiktokHTTPTime},
		lang: ssstikLang,
	}
}

// request mengirim request dengan dua percobaan (sama seperti doRequest di JS).
func (c *ssstikClient) request(method, target string, form url.Values, headers map[string]string) (*http.Response, error) {
	return doTikTokHTTP(c.http, method, target, form, headers)
}

// fetchToken mengambil token s_tt dari halaman utama.
func (c *ssstikClient) fetchToken() (string, error) {
	resp, err := c.request(http.MethodGet, ssstikSite+"/"+c.lang, nil, map[string]string{
		"Accept":  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Referer": ssstikSite + "/",
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ssstik halaman utama HTTP %d", resp.StatusCode)
	}
	m := ssstikTokenRe.FindStringSubmatch(string(body))
	if len(m) != 2 {
		return "", fmt.Errorf("ssstik: token s_tt tidak ditemukan")
	}
	return m[1], nil
}

// submit mengirim URL TikTok dan mengembalikan HTML hasil.
func (c *ssstikClient) submit(tiktokURL, token string) (string, error) {
	form := url.Values{
		"id":     {tiktokURL},
		"locale": {c.lang},
		"tt":     {token},
	}
	resp, err := c.request(http.MethodPost, ssstikSite+"/abc?url=dl", form, map[string]string{
		"Accept":           "text/html, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded; charset=UTF-8",
		"X-Requested-With": "XMLHttpRequest",
		"HX-Request":       "true",
		"Origin":           ssstikSite,
		"Referer":          ssstikSite + "/" + c.lang,
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ssstik submit HTTP %d", resp.StatusCode)
	}
	return string(body), nil
}

// fetchHD meminta link HD; URL aslinya ada di header hx-redirect.
func (c *ssstikClient) fetchHD(res *ssstikResult) (string, error) {
	if res.HDRequest == "" || res.HDToken == "" {
		return "", fmt.Errorf("ssstik: tombol HD tidak tersedia")
	}
	resp, err := c.request(http.MethodPost, absoluteURL(res.HDRequest, ssstikSite), url.Values{"tt": {res.HDToken}}, map[string]string{
		"Accept":           "text/html, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded; charset=UTF-8",
		"X-Requested-With": "XMLHttpRequest",
		"HX-Request":       "true",
		"HX-Target":        "hd_download",
		"HX-Trigger":       "hd_download",
		"HX-Current-URL":   ssstikSite + "/" + c.lang,
		"Origin":           ssstikSite,
		"Referer":          ssstikSite + "/" + c.lang,
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.Header.Get("hx-trigger") != "sssrapidapisuccess" {
		return "", fmt.Errorf("ssstik HD ditolak (hx-trigger=%q)", resp.Header.Get("hx-trigger"))
	}
	redirect := strings.TrimSpace(resp.Header.Get("hx-redirect"))
	if redirect == "" {
		return "", fmt.Errorf("ssstik HD tanpa hx-redirect")
	}
	return absoluteURL(redirect, ssstikSite), nil
}

// download menjalankan seluruh alur ssstik untuk satu URL TikTok.
func (c *ssstikClient) download(tiktokURL string) (*ssstikResult, error) {
	if strings.TrimSpace(tiktokURL) == "" {
		return nil, fmt.Errorf("ssstik: url kosong")
	}
	expanded := expandTikTokShortLink(tiktokURL)

	token, err := c.fetchToken()
	if err != nil {
		return nil, err
	}
	page, err := c.submit(expanded, token)
	if err != nil {
		return nil, err
	}
	res := parseSsstikHTML(page)

	// Hasil kosong biasanya karena token kedaluwarsa: ambil token baru sekali lagi.
	if res.empty() {
		if token, err = c.fetchToken(); err == nil {
			if page, err = c.submit(expanded, token); err == nil {
				res = parseSsstikHTML(page)
			}
		}
	}
	if res.empty() {
		return nil, fmt.Errorf("ssstik: tidak ada media pada hasil (url ditolak?)")
	}

	res.URL = expanded
	res.Creator = tiktokHandleFromURL(expanded)
	if hd, err := c.fetchHD(res); err == nil {
		res.VideoHD = hd
	}
	return res, nil
}

// parseSsstikHTML memisahkan halaman hasil menjadi data yang dipakai bot.
// Fungsi ini murni (tanpa network) supaya bisa diuji dengan fixture.
func parseSsstikHTML(page string) *ssstikResult {
	res := &ssstikResult{}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return res
	}

	res.Author = strings.TrimSpace(doc.Find(".ssr-author h2").First().Text())
	res.Caption = strings.TrimSpace(doc.Find("p.ssr-caption").First().Text())
	res.Duration = strings.TrimSpace(doc.Find(".ssr-dur").First().Text())
	res.Title = firstLine(res.Caption)

	if style, ok := doc.Find(".ssr-poster").First().Attr("style"); ok {
		if m := cssURLRe.FindStringSubmatch(style); len(m) > 1 {
			res.Thumbnail = absoluteURL(strings.TrimSpace(m[1]), ssstikSite)
		}
	}

	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href := absoluteURL(s.AttrOr("href", ""), ssstikSite)
		switch {
		case href == "":
		case ssstikVideoRe.MatchString(href):
			if res.Video == "" {
				res.Video = href
			}
		case strings.Contains(href, "/ssstik/m/"):
			if res.Audio == "" {
				res.Audio = href
			}
		}
	})

	if m := ssstikPreviewRe.FindStringSubmatch(page); len(m) > 1 {
		res.VideoPreview = absoluteURL(m[1], ssstikSite)
	}

	res.HDRequest = doc.Find("#hd_download").AttrOr("data-directurl", "")
	res.HDToken = doc.Find(`input[name="tt"]`).AttrOr("value", "")

	res.Photos = ssstikPhotos(doc)
	if res.Thumbnail == "" && len(res.Photos) > 0 {
		res.Thumbnail = res.Photos[0]
	}
	return res
}

// ssstikPhoto adalah satu entri slides_data milik ssstik.
type ssstikPhoto struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// ssstikPhotos membaca input hidden slides_data untuk postingan foto. Nilainya
// bisa JSON biasa atau JSON yang di-encode base64, dan berisi kunci campuran
// ("0".."n", "maxwidth", "maxheight"), jadi hanya entri bernomor yang dipakai.
func ssstikPhotos(doc *goquery.Document) []string {
	raw := doc.Find(`input[name="slides_data"]`).AttrOr("value", "")
	if raw == "" {
		return nil
	}
	raw = strings.TrimSpace(html.UnescapeString(raw))

	var entries map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		decoded, err := decodeBase64Loose(raw)
		if err != nil {
			return nil
		}
		if err := json.Unmarshal(decoded, &entries); err != nil {
			return nil
		}
	}

	keys := make([]int, 0, len(entries))
	for k := range entries {
		if n, err := strconv.Atoi(k); err == nil {
			keys = append(keys, n)
		}
	}
	sort.Ints(keys)

	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, n := range keys {
		var photo ssstikPhoto
		if json.Unmarshal(entries[strconv.Itoa(n)], &photo) != nil {
			continue
		}
		u := strings.TrimSpace(photo.URL)
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

// toUniversal memetakan hasil ssstik ke struct yang dipakai command bot.
func (r *ssstikResult) toUniversal() *UniversalTikTokData {
	id := tiktokIDFromURL(r.URL)
	if id == "" {
		id = generateNumericID(r.URL)
	}
	title := r.Title
	if title == "" && r.Creator != "" {
		title = "@" + r.Creator
	}
	if title == "" {
		title = r.Author
	}
	video := r.VideoHD
	if video == "" {
		video = r.Video
	}
	isAlbum := len(r.Photos) > 0
	if isAlbum {
		video = ""
	}
	return &UniversalTikTokData{
		ID:        id,
		Title:     title,
		VideoURL:  video,
		AudioURL:  r.Audio,
		IsAlbum:   isAlbum,
		ImageURLs: r.Photos,
		CoverURL:  r.Thumbnail,
	}
}

// ScrapeTikTokUniversal mengambil data TikTok lewat ssstik.io.
func ScrapeTikTokUniversal(tiktokURL string) (*UniversalTikTokData, error) {
	res, err := newSsstikClient().download(tiktokURL)
	if err != nil {
		return nil, err
	}
	return res.toUniversal(), nil
}

// ---------------------------------------------------------------------------
// Helper bersama (dipakai juga oleh provider Musicaldown)
// ---------------------------------------------------------------------------

// doTikTokHTTP mengirim request dengan dua percobaan dan header dasar
// browser; dipakai provider Ssstik dan MusicallDown.
func doTikTokHTTP(client *http.Client, method, target string, form url.Values, headers map[string]string) (*http.Response, error) {
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, err := http.NewRequest(method, target, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", tiktokUA)
		req.Header.Set("Accept-Language", "en-US,en;q=0.9,id;q=0.8")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		time.Sleep(500 * time.Millisecond)
	}
	return nil, lastErr
}

// decodeBase64Loose men-decode base64 standar maupun URL-safe, dengan atau
// tanpa padding.
func decodeBase64Loose(text string) ([]byte, error) {
	encoded := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimSpace(text))
	if rem := len(encoded) % 4; rem != 0 {
		encoded += strings.Repeat("=", 4-rem)
	}
	return base64.StdEncoding.DecodeString(encoded)
}

// absoluteURL melengkapi URL relatif/protokol-relative dari media.
func absoluteURL(raw, site string) string {
	v := strings.TrimSpace(html.UnescapeString(raw))
	switch {
	case v == "":
		return ""
	case strings.HasPrefix(v, "//"):
		return "https:" + v
	case strings.HasPrefix(v, "http://"), strings.HasPrefix(v, "https://"):
		return v
	case strings.HasPrefix(v, "/"):
		return site + v
	default:
		return v
	}
}

// expandTikTokShortLink mengubah link pendek (vm.tiktok.com, vt.tiktok.com)
// menjadi URL kanonik yang bisa dipakai semua provider.
func expandTikTokShortLink(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || tiktokFullURLRe.MatchString(rawURL) {
		return rawURL
	}
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return rawURL
	}
	req.Header.Set("User-Agent", tiktokUA)
	resp, err := client.Do(req)
	if err != nil {
		return rawURL
	}
	defer func() { _ = resp.Body.Close() }()

	if final := resp.Request.URL.String(); tiktokFullURLRe.MatchString(final) {
		return final
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return rawURL
	}
	text := string(body)
	if m := tiktokCanonicalRe.FindStringSubmatch(text); len(m) > 1 {
		return strings.ReplaceAll(html.UnescapeString(m[1]), `\u002F`, "/")
	}
	if m := tiktokCanonicalHTMLLinkRe.FindStringSubmatch(text); len(m) > 1 {
		return html.UnescapeString(m[1])
	}
	return rawURL
}

// tiktokIDFromURL mengambil ID numerik video/foto.
func tiktokIDFromURL(rawURL string) string {
	if m := tiktokIDRe.FindStringSubmatch(rawURL); len(m) > 1 {
		return m[1]
	}
	return ""
}

// tiktokHandleFromURL mengambil username dari URL TikTok.
func tiktokHandleFromURL(rawURL string) string {
	if m := tiktokHandleRe.FindStringSubmatch(rawURL); len(m) > 1 {
		return m[1]
	}
	return ""
}

// firstLine mengambil baris pertama caption sebagai judul.
func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}
