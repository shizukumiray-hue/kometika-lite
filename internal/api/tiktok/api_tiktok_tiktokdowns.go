package tiktok

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Provider TikTokDowns (https://github.com/RidwanzAnphelibelll/TikTokDowns)
// memakai RapidAPI "tiktok-video-no-watermark2". Skema responsnya mirip TikWM
// (play/hdplay/music/cover/author/images), jadi pemetaannya juga serupa.
const (
	tiktokDownsHost = "tiktok-video-no-watermark2.p.rapidapi.com"
	tiktokDownsURL  = "https://" + tiktokDownsHost + "/"
	// Key ini adalah key publik yang di-hardcode di repo TikTokDowns.
	tiktokDownsKey = "b7a226349dmshe6962f8400d6eedp1d6c1ejsne5229da5f4cc"
)

// tiktokDownsResponse struktur respons RapidAPI TikTokDowns.
type tiktokDownsResponse struct {
	Code int              `json:"code"`
	Msg  string           `json:"msg"`
	Data *tiktokDownsData `json:"data"`
}

type tiktokDownsData struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Cover    string   `json:"cover"`
	Play     string   `json:"play"`
	HdPlay   string   `json:"hdplay"`
	WmPlay   string   `json:"wmplay"`
	Music    string   `json:"music"`
	Duration int      `json:"duration"`
	Images   []string `json:"images"`

	Author struct {
		UniqueID string `json:"unique_id"`
		Nickname string `json:"nickname"`
		Avatar   string `json:"avatar"`
	} `json:"author"`

	MusicInfo struct {
		Title string `json:"title"`
		Play  string `json:"play"`
	} `json:"music_info"`
}

// parseTikTokDownsJSON memetakan body JSON TikTokDowns ke UniversalTikTokData.
// Dipisah dari kode jaringan agar bisa diuji dengan fixture.
func parseTikTokDownsJSON(body []byte, videoUrl string) (*UniversalTikTokData, error) {
	var result tiktokDownsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("gagal parsing JSON TikTokDowns: %v", err)
	}
	if result.Code != 0 {
		return nil, fmt.Errorf("API TikTokDowns merespons error: %s", result.Msg)
	}
	data := result.Data
	if data == nil {
		return nil, fmt.Errorf("TikTokDowns tidak mengembalikan data (No results found)")
	}

	// Prioritaskan video tanpa watermark versi HD, lalu SD.
	videoLink := data.HdPlay
	if videoLink == "" {
		videoLink = data.Play
	}

	// Audio: field music utama, fallback ke music_info.play.
	audioLink := data.Music
	if audioLink == "" {
		audioLink = data.MusicInfo.Play
	}

	images := make([]string, 0, len(data.Images))
	for _, img := range data.Images {
		if img != "" {
			images = append(images, img)
		}
	}
	isAlbum := len(images) > 0
	if !isAlbum && videoLink == "" {
		return nil, fmt.Errorf("TikTokDowns tidak mengembalikan video maupun gambar")
	}
	if isAlbum {
		// Untuk postingan foto, JS TikTokDowns tidak mengembalikan video.
		videoLink = ""
	}

	id := data.ID
	if id == "" {
		id = tiktokIDFromURL(videoUrl)
	}

	return &UniversalTikTokData{
		ID:        id,
		Title:     data.Title,
		CoverURL:  data.Cover,
		VideoURL:  videoLink,
		AudioURL:  audioLink,
		IsAlbum:   isAlbum,
		ImageURLs: images,
	}, nil
}

// FetchTikTokDowns mengambil data TikTok lewat RapidAPI yang dipakai repo
// TikTokDowns: POST form url + hd=1 dengan header x-rapidapi-host/key.
func FetchTikTokDowns(videoUrl string) (*UniversalTikTokData, error) {
	formData := url.Values{}
	formData.Set("url", videoUrl)
	formData.Set("hd", "1")

	req, err := http.NewRequest("POST", tiktokDownsURL, strings.NewReader(formData.Encode()))
	if err != nil {
		return nil, fmt.Errorf("gagal membuat request TikTokDowns: %v", err)
	}
	req.Header.Set("User-Agent", "okhttp/3.12.0")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("x-rapidapi-host", tiktokDownsHost)
	req.Header.Set("x-rapidapi-key", tiktokDownsKey)

	client := &http.Client{Timeout: 40 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("koneksi ke TikTokDowns gagal: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Body tetap dibaca saat status bukan 200 karena RapidAPI mengirim
	// alasan kegagalan (kuota, key, langganan) dalam bentuk JSON.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("gagal membaca respons TikTokDowns: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TikTokDowns: %s", rapidAPIErrorMessage(resp.StatusCode, resp.Header, body))
	}

	return parseTikTokDownsJSON(body, videoUrl)
}

// rapidAPIErrorMessage membuat pesan yang jelas untuk kegagalan RapidAPI:
// kuota habis (429), key ditolak/tidak berlangganan (403), key salah (401).
func rapidAPIErrorMessage(status int, header http.Header, body []byte) string {
	var payload struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &payload)
	detail := strings.TrimSpace(payload.Message)

	withDetail := func(msg string) string {
		if detail != "" {
			return msg + ": " + detail
		}
		return msg
	}

	switch status {
	case http.StatusTooManyRequests:
		msg := "kuota RapidAPI habis (HTTP 429)"
		if retry := header.Get("Retry-After"); retry != "" {
			msg += ", coba lagi setelah " + retry + " detik"
		}
		if sisa := header.Get("x-ratelimit-requests-remaining"); sisa != "" {
			msg += ", sisa request: " + sisa
		}
		return withDetail(msg)
	case http.StatusForbidden:
		return withDetail("key RapidAPI ditolak atau tidak berlangganan (HTTP 403)")
	case http.StatusUnauthorized:
		return withDetail("key RapidAPI tidak valid (HTTP 401)")
	default:
		return withDetail(fmt.Sprintf("RapidAPI mengembalikan HTTP %d", status))
	}
}
