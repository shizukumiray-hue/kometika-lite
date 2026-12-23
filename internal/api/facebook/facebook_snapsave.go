package facebook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// --- Struktur respons Snapsave (endpoint wp-json/aio-dl) ---

// snapsaveResponse adalah bentuk JSON dari
// https://fb.snapsave.link/wp-json/aio-dl/video-data/
type snapsaveResponse struct {
	URL       string          `json:"url"`
	Title     string          `json:"title"`
	Thumbnail string          `json:"thumbnail"`
	Source    string          `json:"source"`
	Medias    []snapsaveMedia `json:"medias"`
}

// snapsaveMedia adalah satu varian unduhan (biasanya "sd" dan "hd").
type snapsaveMedia struct {
	URL            string `json:"url"`
	Quality        string `json:"quality"`
	Extension      string `json:"extension"`
	Size           int64  `json:"size"`
	VideoAvailable bool   `json:"videoAvailable"`
	AudioAvailable bool   `json:"audioAvailable"`
}

// snapsaveEndpoints diurutkan dari host yang sekarang aktif.
// fb.snapsave.link adalah lokasi baru; snapsave.link/facebook dipertahankan
// sebagai cadangan kalau host lama dipakai lagi.
var snapsaveEndpoints = []string{
	"https://fb.snapsave.link/wp-json/aio-dl/video-data/",
	"https://snapsave.link/facebook/wp-json/aio-dl/video-data/",
}

// --- Helper Functions ---

func extractFacebookID(url string) string {
	// Pattern: /watch/?v=ID atau /video/ID atau /share/v/ID
	reFb := regexp.MustCompile(`(?:/watch/?\?v=|/video/|/share/v/)([^/?#&]+)`)
	matches := reFb.FindStringSubmatch(url)
	if len(matches) > 1 {
		return matches[1]
	}
	return ""
}

// pickSnapsaveMedia memilih media terbaik: utamakan quality "hd",
// lalu ukuran file terbesar pada quality yang sama.
func pickSnapsaveMedia(medias []snapsaveMedia) *snapsaveMedia {
	var best *snapsaveMedia
	for i := range medias {
		m := &medias[i]
		if m.URL == "" {
			continue
		}
		if best == nil {
			best = m
			continue
		}
		mHD := strings.EqualFold(m.Quality, "hd")
		bestHD := strings.EqualFold(best.Quality, "hd")
		switch {
		case mHD && !bestHD:
			best = m
		case mHD == bestHD && m.Size > best.Size:
			best = m
		}
	}
	return best
}

// fetchSnapsaveJSON memanggil satu endpoint dan mengembalikan respons terurai.
func fetchSnapsaveJSON(endpoint, facebookURL string, client *http.Client) (*snapsaveResponse, error) {
	payload, err := json.Marshal(map[string]string{"url": facebookURL})
	if err != nil {
		return nil, fmt.Errorf("gagal encode payload: %w", err)
	}

	base := endpoint
	if i := strings.Index(endpoint, "/wp-json/"); i > 0 {
		base = endpoint[:i]
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("gagal buat request: %w", err)
	}
	req.Header.Set("authority", strings.TrimPrefix(base, "https://"))
	req.Header.Set("sec-ch-ua", `"Chromium";v="95", ";Not A Brand";v="99"`)
	req.Header.Set("sec-ch-ua-mobile", "?1")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/127.0.0.0 Safari/537.36")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Origin", base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Referer", base+"/facebook/")
	req.Header.Set("Accept-Language", "id-ID,id;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Content-Type", "application/json")

	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request gagal: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("gagal baca response: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status code %d", res.StatusCode)
	}

	var data snapsaveResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("gagal parsing JSON: %w", err)
	}
	if len(data.Medias) == 0 {
		return nil, fmt.Errorf("response tidak berisi media")
	}
	return &data, nil
}

// --- Main Scraping Function ---

// FetchFacebookSnapsave mengambil video Facebook lewat API JSON Snapsave.
// Endpoint lama (action.php HTML ter-obfuscate) sudah tidak dipakai karena
// Snapsave sekarang menyediakan endpoint wp-json yang mengembalikan JSON
// berisi daftar media sd/hd.
func FetchFacebookSnapsave(facebookURL string) (*FacebookUniversalVideoData, error) {
	client := &http.Client{Timeout: 40 * time.Second}

	var lastErr error
	for _, endpoint := range snapsaveEndpoints {
		resp, err := fetchSnapsaveJSON(endpoint, facebookURL, client)
		if err != nil {
			lastErr = err
			continue
		}

		media := pickSnapsaveMedia(resp.Medias)
		if media == nil {
			lastErr = fmt.Errorf("tidak ada URL media pada response")
			continue
		}

		result := &FacebookUniversalVideoData{
			Title:    resp.Title,
			CoverURL: resp.Thumbnail,
			VidioURL: media.URL,
		}
		if result.Title == "" {
			result.Title = "Facebook"
		}

		// ID dipakai untuk nama file dan cache audio.
		fbID := extractFacebookID(facebookURL)
		if fbID == "" {
			fbID = facebookURL
		}
		result.ID = strconv.FormatUint(uint64(crc32.ChecksumIEEE([]byte(fbID))), 10)

		if result.VidioURL == "" {
			lastErr = fmt.Errorf("URL video kosong")
			continue
		}
		return result, nil
	}

	return nil, fmt.Errorf("Snapsave gagal: %w", lastErr)
}
