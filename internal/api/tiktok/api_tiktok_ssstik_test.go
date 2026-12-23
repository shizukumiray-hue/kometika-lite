package tiktok

import (
	"os"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

// readFixture membaca file HTML dari testdata.
func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("gagal membaca fixture %s: %v", name, err)
	}
	return string(raw)
}

func TestParseSsstikHTMLVideo(t *testing.T) {
	res := parseSsstikHTML(readFixture(t, "ssstik_result.html"))

	if res.empty() {
		t.Fatal("hasil parsing tidak boleh kosong")
	}
	if !ssstikVideoRe.MatchString(res.Video) {
		t.Errorf("Video harus link tikcdn, dapat %q", res.Video)
	}
	if !strings.Contains(res.Audio, "tikcdn.io/ssstik/m/") {
		t.Errorf("Audio tidak valid: %q", res.Audio)
	}
	if !strings.Contains(res.Thumbnail, "tikcdn.io/ssstik/p/") {
		t.Errorf("Thumbnail tidak valid: %q", res.Thumbnail)
	}
	if !strings.Contains(res.VideoPreview, "tikcdn.io/ssstik/v/") {
		t.Errorf("VideoPreview tidak valid: %q", res.VideoPreview)
	}
	if res.Author == "" {
		t.Error("Author kosong")
	}
	if !strings.Contains(res.Caption, "gakuat") {
		t.Errorf("Caption tidak sesuai: %q", res.Caption)
	}
	if res.Duration != "00:52" {
		t.Errorf("Duration = %q, mau 00:52", res.Duration)
	}
	if res.HDRequest == "" || res.HDToken == "" {
		t.Errorf("data HD tidak lengkap: request=%q token=%q", res.HDRequest, res.HDToken)
	}
	if len(res.Photos) != 0 {
		t.Errorf("video tidak boleh punya foto, dapat %d", len(res.Photos))
	}
}

func TestParseSsstikHTMLPhoto(t *testing.T) {
	res := parseSsstikHTML(readFixture(t, "ssstik_photo.html"))

	if len(res.Photos) != 15 {
		t.Fatalf("Photos = %d, mau 15", len(res.Photos))
	}
	if res.Video != "" {
		t.Errorf("postingan foto tidak boleh punya video: %q", res.Video)
	}
	if res.Thumbnail != res.Photos[0] {
		t.Errorf("Thumbnail harus fallback ke foto pertama, dapat %q", res.Thumbnail)
	}
	universal := res.toUniversal()
	if !universal.IsAlbum || len(universal.ImageURLs) != 15 {
		t.Errorf("album tidak terdeteksi: %+v", universal)
	}
	if universal.VideoURL != "" {
		t.Errorf("VideoURL album harus kosong, dapat %q", universal.VideoURL)
	}
}

func TestSsstikResultToUniversal(t *testing.T) {
	res := &ssstikResult{
		URL:       "https://www.tiktok.com/@shishiho0/video/7721328825262443797",
		Title:     "judul video",
		Video:     "https://tikcdn.io/ssstik/1?st=x",
		VideoHD:   "https://tikcdn.io/ssstik/hd",
		Audio:     "https://tikcdn.io/ssstik/m/x",
		Thumbnail: "https://tikcdn.io/ssstik/p/x",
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

func TestSsstikResultToUniversalAlbum(t *testing.T) {
	res := &ssstikResult{
		URL:    "https://www.tiktok.com/@user/photo/111",
		Title:  "album",
		Video:  "https://tikcdn.io/ssstik/1?st=x",
		Photos: []string{"https://a/1.jpg", "https://a/2.jpg"},
	}
	got := res.toUniversal()

	if !got.IsAlbum || len(got.ImageURLs) != 2 {
		t.Errorf("album tidak terdeteksi: %+v", got)
	}
	if got.VideoURL != "" {
		t.Errorf("VideoURL harus kosong untuk album, dapat %q", got.VideoURL)
	}
	if got.ID != "111" {
		t.Errorf("ID = %q", got.ID)
	}
}

func TestSsstikPhotos(t *testing.T) {
	page := `<input name="slides_data" value="{&quot;1&quot;:{&quot;url&quot;:&quot;https://b&quot;},&quot;0&quot;:{&quot;url&quot;:&quot;https://a&quot;}}">`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatalf("gagal parse HTML: %v", err)
	}

	got := ssstikPhotos(doc)
	want := []string{"https://a", "https://b"}
	if len(got) != len(want) {
		t.Fatalf("ssstikPhotos = %v, mau %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("urutan foto salah: %v, mau %v", got, want)
			break
		}
	}
}
