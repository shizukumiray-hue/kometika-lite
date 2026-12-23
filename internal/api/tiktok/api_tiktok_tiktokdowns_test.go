package tiktok

import (
	"net/http"
	"strings"
	"testing"
)

func TestParseTikTokDownsVideo(t *testing.T) {
	body := []byte(`{
		"code": 0, "msg": "success",
		"data": {
			"id": "7702734531178040583",
			"title": "contoh video",
			"cover": "https://cdn.example/cover.jpg",
			"play": "https://cdn.example/sd.mp4",
			"hdplay": "https://cdn.example/hd.mp4",
			"music": "https://cdn.example/audio.mp3",
			"duration": 9,
			"images": null,
			"author": {"unique_id": "user", "nickname": "User"},
			"music_info": {"title": "lagu", "play": "https://cdn.example/audio2.mp3"}
		}
	}`)

	data, err := parseTikTokDownsJSON(body, "https://vm.tiktok.com/ZSabc/")
	if err != nil {
		t.Fatalf("tidak boleh error: %v", err)
	}
	if data.IsAlbum {
		t.Error("video biasa tidak boleh dianggap album")
	}
	if data.VideoURL != "https://cdn.example/hd.mp4" {
		t.Errorf("VideoURL harus HD, dapat %q", data.VideoURL)
	}
	if data.AudioURL != "https://cdn.example/audio.mp3" {
		t.Errorf("AudioURL = %q, mau music utama", data.AudioURL)
	}
	if data.CoverURL != "https://cdn.example/cover.jpg" {
		t.Errorf("CoverURL = %q", data.CoverURL)
	}
	if data.ID != "7702734531178040583" {
		t.Errorf("ID = %q", data.ID)
	}
	if len(data.ImageURLs) != 0 {
		t.Errorf("ImageURLs harus kosong, dapat %v", data.ImageURLs)
	}
}

func TestParseTikTokDownsAlbum(t *testing.T) {
	body := []byte(`{
		"code": 0, "msg": "success",
		"data": {
			"id": "111",
			"title": "contoh foto",
			"cover": "https://cdn.example/cover.jpg",
			"play": "https://cdn.example/video.mp4",
			"hdplay": "https://cdn.example/hd.mp4",
			"music": "https://cdn.example/audio.mp3",
			"images": ["https://cdn.example/1.jpg", "", "https://cdn.example/2.jpg"]
		}
	}`)

	data, err := parseTikTokDownsJSON(body, "")
	if err != nil {
		t.Fatalf("tidak boleh error: %v", err)
	}
	if !data.IsAlbum {
		t.Fatal("postingan foto harus IsAlbum")
	}
	if len(data.ImageURLs) != 2 {
		t.Errorf("ImageURLs = %v, mau 2 gambar (yang kosong dibuang)", data.ImageURLs)
	}
	if data.VideoURL != "" {
		t.Errorf("VideoURL album harus kosong, dapat %q", data.VideoURL)
	}
	if data.AudioURL != "https://cdn.example/audio.mp3" {
		t.Errorf("AudioURL = %q", data.AudioURL)
	}
}

func TestParseTikTokDownsFallbacks(t *testing.T) {
	// Tanpa hdplay/music: harus jatuh ke play dan music_info.play.
	body := []byte(`{"code":0,"data":{"play":"https://cdn/sd.mp4","music_info":{"play":"https://cdn/m.mp3"}}}`)
	data, err := parseTikTokDownsJSON(body, "https://www.tiktok.com/@user/video/7702734531178040583")
	if err != nil {
		t.Fatalf("tidak boleh error: %v", err)
	}
	if data.VideoURL != "https://cdn/sd.mp4" || data.AudioURL != "https://cdn/m.mp3" {
		t.Errorf("fallback salah: video=%q audio=%q", data.VideoURL, data.AudioURL)
	}
	if data.ID != "7702734531178040583" {
		t.Errorf("ID harus diambil dari URL, dapat %q", data.ID)
	}
}

func TestParseTikTokDownsError(t *testing.T) {
	if _, err := parseTikTokDownsJSON([]byte(`{"code":1,"msg":"limit","data":null}`), ""); err == nil {
		t.Error("code != 0 harus error")
	}
	if _, err := parseTikTokDownsJSON([]byte(`{"code":0,"msg":"success","data":null}`), ""); err == nil {
		t.Error("data null harus error")
	}
	if _, err := parseTikTokDownsJSON([]byte(`<html>`), ""); err == nil {
		t.Error("HTML bukan JSON harus error")
	}
}

func TestRapidAPIErrorMessage(t *testing.T) {
	header := http.Header{}
	header.Set("Retry-After", "30")
	header.Set("x-ratelimit-requests-remaining", "0")

	msg := rapidAPIErrorMessage(http.StatusTooManyRequests, header, []byte(`{"message":"Too Many Requests"}`))
	for _, want := range []string{"429", "30", "Too Many Requests"} {
		if !strings.Contains(msg, want) {
			t.Errorf("pesan 429 %q harus mengandung %q", msg, want)
		}
	}

	msg = rapidAPIErrorMessage(http.StatusForbidden, http.Header{}, []byte(`{"message":"You are not subscribed to this API."}`))
	if !strings.Contains(msg, "403") || !strings.Contains(msg, "not subscribed") {
		t.Errorf("pesan 403 tidak jelas: %q", msg)
	}

	msg = rapidAPIErrorMessage(http.StatusInternalServerError, http.Header{}, nil)
	if !strings.Contains(msg, "500") {
		t.Errorf("pesan 500 harus menyebut status: %q", msg)
	}
}
