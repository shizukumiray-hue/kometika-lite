package tiktok

// Provider MusicallDown (https://musicaldown.com) untuk TikTok.
//
// Alur mengikuti musicaldown.js versi terbaru:
//  1. GET /en untuk cookie sesi (halaman harus memuat form "submit-form").
//  2. POST /verify action=token untuk mendapatkan token.
//  3. POST /verify action=submit (url, lang, token) untuk mendapatkan ticket.
//     Kalau server membalas 403, token diambil ulang dengan retry=1.
//  4. POST /download (url, lang, token, ticket) berisi halaman hasil:
//     link MP4/HD/MP3/watermark, thumbnail, caption, dan data album.
//  5. Kalau audio kosong, tombol Mp3Button (data-mp3 + data-token) dipakai
//     untuk meminta konversi MP3 ke /action/mp3.
//
// Semua tahap memakai cookie jar yang sama dan setiap request dicoba dua kali.

import (
	"encoding/json"
	"fmt"
	"hash/crc32"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

const musicaldownSite = "https://musicaldown.com"

// musicaldownClient menyimpan cookie dan bahasa untuk satu proses scraping.
type musicaldownClient struct {
	http *http.Client
	lang string
}

func newMusicallDownClient() *musicaldownClient {
	jar, _ := cookiejar.New(nil)
	return &musicaldownClient{
		http: &http.Client{Jar: jar, Timeout: tiktokHTTPTime},
		lang: "en",
	}
}

// musicaldownResult adalah data mentah hasil halaman musicaldown.
type musicaldownResult struct {
	URL            string
	Title          string
	Caption        string
	Creator        string
	Thumbnail      string
	Video          string
	VideoHD        string
	VideoWatermark string
	Audio          string
	MP3Ticket      string
	MP3Token       string
	Photos         []string
}

func (r *musicaldownResult) empty() bool {
	return r.Video == "" && r.VideoHD == "" && r.Audio == "" && r.Thumbnail == "" && len(r.Photos) == 0
}

func (c *musicaldownClient) request(method, target string, form url.Values, headers map[string]string) (*http.Response, error) {
	return doTikTokHTTP(c.http, method, target, form, headers)
}

// mdVerifyResponse adalah balasan JSON dari /verify.
type mdVerifyResponse struct {
	Token  string          `json:"token"`
	Ticket string          `json:"ticket"`
	Error  json.RawMessage `json:"error"`
}

// errMessage mengubah field error (string atau objek) menjadi error Go.
func (r mdVerifyResponse) errMessage() error {
	if len(r.Error) == 0 || string(r.Error) == "null" {
		return nil
	}
	var text string
	if json.Unmarshal(r.Error, &text) == nil && strings.TrimSpace(text) != "" {
		return fmt.Errorf("%s", text)
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(r.Error, &obj) == nil && strings.TrimSpace(obj.Message) != "" {
		return fmt.Errorf("%s", obj.Message)
	}
	return fmt.Errorf("error tidak dikenal: %s", string(r.Error))
}

// verify memanggil /verify dan mengembalikan data, status HTTP, dan error.
func (c *musicaldownClient) verify(form url.Values) (mdVerifyResponse, int, error) {
	var out mdVerifyResponse
	resp, err := c.request(http.MethodPost, musicaldownSite+"/verify", form, map[string]string{
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded;charset=UTF-8",
		"X-Requested-With": "XMLHttpRequest",
		"Origin":           musicaldownSite,
		"Referer":          musicaldownSite + "/en",
	})
	if err != nil {
		return out, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, resp.StatusCode, err
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, resp.StatusCode, fmt.Errorf("musicaldown verify bukan JSON (HTTP %d): %s", resp.StatusCode, truncateText(string(body), 120))
	}
	if resp.StatusCode != http.StatusOK {
		if e := out.errMessage(); e != nil {
			return out, resp.StatusCode, e
		}
		return out, resp.StatusCode, fmt.Errorf("musicaldown verify HTTP %d", resp.StatusCode)
	}
	return out, resp.StatusCode, nil
}

// fetchToken mengambil token awal; retry=true dipakai setelah 403.
func (c *musicaldownClient) fetchToken(retry bool) (string, error) {
	form := url.Values{"action": {"token"}, "lang": {c.lang}}
	if retry {
		form.Set("retry", "1")
	}
	data, _, err := c.verify(form)
	if err != nil {
		return "", err
	}
	if data.Token == "" {
		return "", fmt.Errorf("musicaldown: token kosong")
	}
	return data.Token, nil
}

// fetchTicket meminta ticket; token yang dipakai dikembalikan agar request
// /download berikutnya memakai token yang sama.
func (c *musicaldownClient) fetchTicket(tiktokURL, token string) (string, string, error) {
	form := url.Values{
		"action": {"submit"},
		"url":    {tiktokURL},
		"lang":   {c.lang},
		"token":  {token},
	}
	data, status, err := c.verify(form)
	if err != nil && status == http.StatusForbidden {
		newToken, tokenErr := c.fetchToken(true)
		if tokenErr != nil {
			return "", token, err
		}
		token = newToken
		form.Set("token", token)
		data, _, err = c.verify(form)
	}
	if err != nil {
		return "", token, err
	}
	if data.Ticket == "" {
		return "", token, fmt.Errorf("musicaldown: ticket kosong")
	}
	return data.Ticket, token, nil
}

// download menjalankan seluruh alur musicaldown untuk satu URL TikTok.
func (c *musicaldownClient) download(tiktokURL string) (*musicaldownResult, error) {
	if strings.TrimSpace(tiktokURL) == "" {
		return nil, fmt.Errorf("musicaldown: url kosong")
	}
	expanded := expandTikTokShortLink(tiktokURL)

	resp, err := c.request(http.MethodGet, musicaldownSite+"/en", nil, map[string]string{
		"Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	})
	if err != nil {
		return nil, err
	}
	home, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(home), "submit-form") {
		return nil, fmt.Errorf("musicaldown: halaman utama tidak valid (HTTP %d)", resp.StatusCode)
	}

	token, err := c.fetchToken(false)
	if err != nil {
		return nil, err
	}
	ticket, token, err := c.fetchTicket(expanded, token)
	if err != nil {
		return nil, err
	}

	resp, err = c.request(http.MethodPost, musicaldownSite+"/download", url.Values{
		"url":    {expanded},
		"lang":   {c.lang},
		"token":  {token},
		"ticket": {ticket},
	}, map[string]string{
		"Accept":       "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       musicaldownSite,
		"Referer":      musicaldownSite + "/en",
	})
	if err != nil {
		return nil, err
	}
	page, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("musicaldown download HTTP %d", resp.StatusCode)
	}

	res := parseMusicaldownHTML(string(page), expanded)
	res.URL = expanded
	if res.empty() {
		return nil, fmt.Errorf("musicaldown: tidak ada media pada hasil")
	}
	if res.Audio == "" && res.MP3Ticket != "" && res.MP3Token != "" {
		if mp3 := c.convertMP3(res.MP3Ticket, res.MP3Token); mp3 != "" {
			res.Audio = mp3
		}
	}
	return res, nil
}

// convertMP3 meminta konversi audio lewat tombol Mp3Button.
func (c *musicaldownClient) convertMP3(ticket, token string) string {
	resp, err := c.request(http.MethodPost, musicaldownSite+"/action/mp3", url.Values{
		"ticket": {ticket},
		"token":  {token},
	}, map[string]string{
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Content-Type":     "application/x-www-form-urlencoded; charset=UTF-8",
		"X-Requested-With": "XMLHttpRequest",
		"Origin":           musicaldownSite,
		"Referer":          musicaldownSite + "/en",
	})
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	var data struct {
		Success bool   `json:"success"`
		URL     string `json:"url"`
	}
	if json.Unmarshal(body, &data) != nil || !data.Success {
		return ""
	}
	return strings.TrimSpace(data.URL)
}

// mdSlides adalah payload data-slides (album foto).
type mdSlides struct {
	Images []string `json:"images"`
	Music  string   `json:"music"`
	Musicd int      `json:"musicd"`
	Author string   `json:"author"`
}

// decodeSlidesPayload membaca atribut data-slides yang bisa berupa JSON biasa
// atau JSON yang di-encode base64.
func decodeSlidesPayload(doc *goquery.Document) *mdSlides {
	raw := doc.Find("[data-slides]").First().AttrOr("data-slides", "")
	if raw == "" {
		return nil
	}
	clean := html.UnescapeString(raw)
	candidates := []string{clean}

	b64 := strings.NewReplacer("-", "+", "_", "/").Replace(clean)
	if rem := len(b64) % 4; rem != 0 {
		b64 += strings.Repeat("=", 4-rem)
	}
	if decoded, err := decodeBase64Loose(clean); err == nil {
		candidates = append(candidates, string(decoded))
	}

	for _, candidate := range candidates {
		var slides mdSlides
		if json.Unmarshal([]byte(candidate), &slides) != nil {
			continue
		}
		if len(slides.Images) > 0 || slides.Music != "" || slides.Author != "" {
			return &slides
		}
	}
	return nil
}

// linksForEvent mengumpulkan href anchor dengan data-event tertentu.
func linksForEvent(doc *goquery.Document, event string) []string {
	var out []string
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		if s.AttrOr("data-event", "") != event {
			return
		}
		if href := absoluteURL(s.AttrOr("href", ""), musicaldownSite); href != "" {
			out = append(out, href)
		}
	})
	return out
}

func firstLink(links []string) string {
	if len(links) == 0 {
		return ""
	}
	return links[0]
}

// fallbackPhotos dipakai kalau data-slides tidak ada.
func fallbackPhotos(doc *goquery.Document) []string {
	if links := linksForEvent(doc, "photo_download_click"); len(links) > 0 {
		return links
	}
	var out []string
	doc.Find("div#photo-gallery img, div.photo-gallery img").Each(func(_ int, s *goquery.Selection) {
		src := absoluteURL(s.AttrOr("src", ""), musicaldownSite)
		if strings.Contains(src, "muscdn.app") || strings.Contains(src, "tiktokcdn") {
			out = append(out, src)
		}
	})
	return out
}

// parseMusicaldownHTML memisahkan halaman hasil menjadi data yang dipakai bot.
// Fungsi ini murni (tanpa network) supaya bisa diuji dengan fixture.
func parseMusicaldownHTML(page, tiktokURL string) *musicaldownResult {
	res := &musicaldownResult{URL: tiktokURL}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		return res
	}

	if slides := decodeSlidesPayload(doc); slides != nil {
		for _, img := range slides.Images {
			if u := absoluteURL(img, musicaldownSite); u != "" {
				res.Photos = append(res.Photos, u)
			}
		}
		res.Creator = strings.TrimSpace(slides.Author)
	}

	res.Caption = strings.TrimSpace(doc.Find("div.post-caption pre").First().Text())
	res.Title = firstLine(res.Caption)
	if res.Title == "" && res.Creator != "" {
		res.Title = "@" + res.Creator
	}
	if res.Title == "" {
		if title := strings.TrimSpace(doc.Find("title").First().Text()); title != "" {
			res.Title = strings.TrimSpace(strings.SplitN(title, "-", 2)[0])
		}
	}

	if img := doc.Find("div.video-cover img").First(); img.Length() > 0 {
		res.Thumbnail = absoluteURL(img.AttrOr("src", ""), musicaldownSite)
		if res.Thumbnail == "" {
			res.Thumbnail = absoluteURL(img.AttrOr("data-src", ""), musicaldownSite)
		}
	}
	if res.Thumbnail == "" && len(res.Photos) > 0 {
		res.Thumbnail = res.Photos[0]
	}

	if music := doc.Find("div.music-file audio").AttrOr("src", ""); music != "" {
		res.Audio = absoluteURL(music, musicaldownSite)
	}
	if res.Audio == "" {
		if music := doc.Find("div.music-file audio source").AttrOr("src", ""); music != "" {
			res.Audio = absoluteURL(music, musicaldownSite)
		}
	}

	res.VideoHD = firstLink(linksForEvent(doc, "hd_download_click"))
	res.Video = firstLink(linksForEvent(doc, "mp4_download_click"))
	res.VideoWatermark = firstLink(linksForEvent(doc, "watermark_download_click"))
	if res.Audio == "" {
		res.Audio = firstLink(linksForEvent(doc, "mp3_download_click"))
	}

	if btn := doc.Find("[data-mp3][data-token]").First(); btn.Length() > 0 {
		res.MP3Ticket = btn.AttrOr("data-mp3", "")
		res.MP3Token = btn.AttrOr("data-token", "")
	}

	if len(res.Photos) == 0 {
		res.Photos = fallbackPhotos(doc)
	}
	return res
}

// toUniversal memetakan hasil musicaldown ke struct yang dipakai command bot.
func (r *musicaldownResult) toUniversal() *UniversalTikTokData {
	id := tiktokIDFromURL(r.URL)
	if id == "" {
		id = generateNumericID(r.URL)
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
		Title:     r.Title,
		VideoURL:  video,
		AudioURL:  r.Audio,
		IsAlbum:   isAlbum,
		ImageURLs: r.Photos,
		CoverURL:  r.Thumbnail,
	}
}

// FetchMusicallDown mengambil data TikTok lewat musicaldown.com.
func FetchMusicallDown(tiktokURL string) (*UniversalTikTokData, error) {
	res, err := newMusicallDownClient().download(tiktokURL)
	if err != nil {
		return nil, err
	}
	return res.toUniversal(), nil
}

// generateNumericID membuat ID numerik dari string (fallback bila URL tidak
// memuat ID video).
func generateNumericID(shortcode string) string {
	hash := crc32.ChecksumIEEE([]byte(shortcode))
	return strconv.FormatUint(uint64(hash), 10)
}

// truncateText memotong teks panjang untuk pesan error.
func truncateText(text string, max int) string {
	text = strings.TrimSpace(text)
	if len(text) <= max {
		return text
	}
	return text[:max] + "..."
}
