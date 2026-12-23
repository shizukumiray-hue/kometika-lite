package tiktok

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func TestParseMusicaldownHTMLVideo(t *testing.T) {
	res := parseMusicaldownHTML(
		readFixture(t, "musicaldown_result.html"),
		"https://www.tiktok.com/@shishiho0/video/7721328825262443797",
	)

	if res.empty() {
		t.Fatal("hasil parsing tidak boleh kosong")
	}
	if !strings.Contains(res.Caption, "gakuat") {
		t.Errorf("Caption tidak sesuai: %q", res.Caption)
	}
	if !strings.Contains(res.Title, "gakuat") {
		t.Errorf("Title tidak sesuai: %q", res.Title)
	}
	if res.VideoHD == "" || res.Video == "" {
		t.Fatalf("link video kosong: hd=%q biasa=%q", res.VideoHD, res.Video)
	}
	if res.VideoHD == res.Video {
		t.Error("link HD harus berbeda dari MP4 biasa")
	}
	if res.VideoWatermark == "" {
		t.Error("link watermark kosong")
	}
	if res.Audio == "" {
		t.Error("audio kosong")
	}
	if res.Thumbnail == "" {
		t.Error("thumbnail kosong")
	}
	if len(res.Photos) != 0 {
		t.Errorf("video tidak boleh punya foto, dapat %d", len(res.Photos))
	}
}

func TestMusicaldownResultToUniversal(t *testing.T) {
	res := &musicaldownResult{
		URL:       "https://www.tiktok.com/@shishiho0/video/7721328825262443797",
		Title:     "judul",
		Video:     "https://v/sd.mp4",
		VideoHD:   "https://v/hd.mp4",
		Audio:     "https://v/mp3",
		Thumbnail: "https://v/cover.jpg",
	}
	got := res.toUniversal()

	if got.ID != "7721328825262443797" {
		t.Errorf("ID = %q", got.ID)
	}
	if got.VideoURL != res.VideoHD {
		t.Errorf("VideoURL harus HD, dapat %q", got.VideoURL)
	}
	if got.AudioURL != res.Audio || got.CoverURL != res.Thumbnail {
		t.Errorf("audio/cover tidak terpetakan: %+v", got)
	}
	if got.IsAlbum {
		t.Error("video tidak boleh dianggap album")
	}
}

func TestMusicaldownResultToUniversalAlbum(t *testing.T) {
	res := &musicaldownResult{
		URL:    "https://www.tiktok.com/@user/photo/222",
		Title:  "album",
		Video:  "https://v/sd.mp4",
		Photos: []string{"https://a/1.jpg"},
	}
	got := res.toUniversal()

	if !got.IsAlbum || len(got.ImageURLs) != 1 {
		t.Errorf("album tidak terdeteksi: %+v", got)
	}
	if got.VideoURL != "" {
		t.Errorf("VideoURL harus kosong untuk album, dapat %q", got.VideoURL)
	}
	if got.ID != "222" {
		t.Errorf("ID = %q", got.ID)
	}
}

func TestDecodeSlidesPayloadJSON(t *testing.T) {
	page := `<div data-slides="{&quot;images&quot;:[&quot;https://a/1.jpg&quot;,&quot;https://a/2.jpg&quot;],&quot;music&quot;:&quot;https://a/m.mp3&quot;,&quot;author&quot;:&quot;tester&quot;}"></div>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatalf("gagal parse HTML: %v", err)
	}

	slides := decodeSlidesPayload(doc)
	if slides == nil {
		t.Fatal("slides nil")
	}
	if len(slides.Images) != 2 {
		t.Errorf("Images = %v", slides.Images)
	}
	if slides.Music != "https://a/m.mp3" || slides.Author != "tester" {
		t.Errorf("music/author salah: %+v", slides)
	}
}

func TestDecodeSlidesPayloadBase64(t *testing.T) {
	payload := `{"images":["https://a/1.jpg"],"music":"https://a/m.mp3","author":"b64"}`
	encoded := base64.StdEncoding.EncodeToString([]byte(payload))
	page := `<div data-slides="` + encoded + `"></div>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatalf("gagal parse HTML: %v", err)
	}

	slides := decodeSlidesPayload(doc)
	if slides == nil {
		t.Fatal("slides nil")
	}
	if len(slides.Images) != 1 || slides.Author != "b64" {
		t.Errorf("hasil base64 salah: %+v", slides)
	}
}

func TestTikTokHelpers(t *testing.T) {
	if got := tiktokIDFromURL("https://www.tiktok.com/@x/video/123?is_from_webapp=1"); got != "123" {
		t.Errorf("tiktokIDFromURL = %q", got)
	}
	if got := tiktokHandleFromURL("https://www.tiktok.com/@shishiho0/video/123"); got != "shishiho0" {
		t.Errorf("tiktokHandleFromURL = %q", got)
	}
	if got := absoluteURL("//cdn.x/a.mp4", "https://ssstik.io"); got != "https://cdn.x/a.mp4" {
		t.Errorf("absoluteURL protokol-relative = %q", got)
	}
	if got := absoluteURL("/abc?url=dl", "https://ssstik.io"); got != "https://ssstik.io/abc?url=dl" {
		t.Errorf("absoluteURL relatif = %q", got)
	}
	if got := firstLine("baris satu\nbaris dua"); got != "baris satu" {
		t.Errorf("firstLine = %q", got)
	}
}
