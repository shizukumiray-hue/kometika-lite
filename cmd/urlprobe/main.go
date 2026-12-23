// Command urlprobe mengambil URL media (video, audio, foto, thumbnail) hasil
// provider downloader yang dipakai bot, lalu memeriksa header respons setiap
// URL untuk mendeteksi Cloudflare challenge.
//
// cmd/apitest hanya melaporkan jumlah media, bukan URL-nya. Tool ini melengkapi
// itu: satu URL halaman di-resolve lewat orchestrator fallback platform terkait,
// semua URL media yang didapat diprobe, dan header penting (Server, Cf-Ray,
// Cf-Mitigated, Cf-Cache-Status, Content-Type, Location) dicetak.
//
// Setiap URL diprobe dua kali:
//   - plain : net/http biasa (apa yang dilihat CDN dari client polos)
//   - cloak : httpcloak dengan preset browser (client yang dipakai bot saat
//     mengunduh video/thumbnail di internal/api/api_stream_down.go)
//
// Contoh pemakaian:
//
//	go run ./cmd/urlprobe -url "https://vm.tiktok.com/ZSG35NwEj/"
//	go run ./cmd/urlprobe -platform instagram -max 2 -url "https://www.instagram.com/reel/XXXX/"
//	go run ./cmd/urlprobe -cloak=false -url "https://www.facebook.com/share/r/1ErswQZ4jy/"
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sardanioss/httpcloak/client"
	"go.uber.org/zap"

	"kometika-lite/internal/api/facebook"
	"kometika-lite/internal/api/instagram"
	"kometika-lite/internal/api/tiktok"
)

// mediaItem adalah satu URL media yang akan diprobe.
type mediaItem struct {
	kind string // video, audio, foto, thumbnail
	url  string
}

// probeResult menyimpan bagian respons yang dibutuhkan untuk diagnosis.
type probeResult struct {
	status int
	proto  string // h2, h3, HTTP/1.1, ...
	header http.Header
	body   []byte // hanya beberapa KB pertama, cukup untuk mengenali halaman challenge
}

const (
	// probeUA dipakai client plain. Disamakan dengan browser umum supaya CDN
	// tidak menolak karena User-Agent aneh.
	probeUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"

	// probeBodyLimit membatasi body yang dibaca. Range 0-4095 diminta lebih
	// dulu; kalau server mengabaikan Range, koneksi ditutup setelah batas ini
	// sehingga video besar tidak ikut terunduh.
	probeBodyLimit = 4096

	// cloakPreset adalah preset browser yang dipakai untuk probe httpcloak.
	cloakPreset = "chrome-144"
)

// challengeMarkers adalah potongan teks khas halaman Cloudflare challenge /
// block. Hanya dicek untuk respons non-media supaya body biner tidak memicu
// positif palsu.
var challengeMarkers = []string{
	"just a moment",
	"cf-challenge",
	"challenge-platform",
	"attention required",
	"cf_chl_opt",
	"cf_chl_",
}

func main() {
	var urls []string

	platformFlag := flag.String("platform", "", "tiktok, instagram, facebook, atau twitter (kosong = ditebak dari URL)")
	maxPerKind := flag.Int("max", 3, "maksimal URL diprobe per jenis media")
	timeoutFlag := flag.Duration("timeout", 25*time.Second, "batas waktu per permintaan")
	cloakFlag := flag.Bool("cloak", true, "probe juga dengan httpcloak (client yang dipakai bot)")
	flag.Func("url", "URL halaman yang diuji (bisa diulang)", func(v string) error {
		urls = append(urls, v)
		return nil
	})
	flag.Parse()

	if len(urls) == 0 {
		fmt.Fprintln(os.Stderr, "error: minimal satu -url")
		flag.Usage()
		os.Exit(2)
	}

	plainClient := &http.Client{Timeout: *timeoutFlag}

	// Satu client httpcloak dipakai ulang untuk semua URL supaya handshake TLS
	// dan cache koneksinya tidak dibangun ulang tiap probe.
	var cloakClient *client.Client
	if *cloakFlag {
		cloakClient = client.NewClient(cloakPreset,
			client.WithTimeout(*timeoutFlag),
			client.WithRetry(0),
		)
		defer cloakClient.Close()
	}

	for _, pageURL := range urls {
		platform := *platformFlag
		if platform == "" {
			platform = platformFromURL(pageURL)
		}
		if platform == "" {
			fmt.Printf("\n== %s\n  ! platform tidak dikenal, lewati\n", pageURL)
			continue
		}

		fmt.Printf("\n== %s  %s\n", platform, pageURL)

		items, err := resolveMedia(platform, pageURL)
		if err != nil {
			fmt.Printf("  ! resolve gagal: %s\n", oneLine(err.Error()))
			continue
		}
		if len(items) == 0 {
			fmt.Println("  ! provider tidak mengembalikan media")
			continue
		}

		counts := make(map[string]int)
		seen := make(map[string]bool)
		for _, it := range items {
			if seen[it.url] {
				continue
			}
			seen[it.url] = true
			if counts[it.kind] >= *maxPerKind {
				continue
			}
			counts[it.kind]++

			fmt.Printf("  %-9s %s\n", it.kind, shorten(it.url, 200))

			if r, err := probePlain(plainClient, it.url); err != nil {
				fmt.Printf("    plain   ! %s\n", oneLine(err.Error()))
			} else {
				fmt.Printf("    plain   %s\n            => %s\n", r.summary(), r.verdict())
			}

			if cloakClient != nil {
				if r, err := probeCloak(cloakClient, it.url, *timeoutFlag); err != nil {
					fmt.Printf("    cloak   ! %s\n", oneLine(err.Error()))
				} else {
					fmt.Printf("    cloak   %s\n            => %s\n", r.summary(), r.verdict())
				}
			}
		}
	}
}

// resolveMedia menjalankan orchestrator fallback platform dan mengumpulkan URL
// media yang dihasilkan.
func resolveMedia(platform, pageURL string) ([]mediaItem, error) {
	ctx := context.Background()
	var items []mediaItem

	switch platform {
	case "tiktok":
		d, stream, err := tiktok.FetchTikTokDataWithFallback(ctx, zap.NewNop(), pageURL, nil)
		if stream != nil {
			_ = stream.Close()
		}
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, fmt.Errorf("data tiktok kosong")
		}
		if d.IsAlbum {
			for _, u := range d.ImageURLs {
				items = append(items, mediaItem{"foto", u})
			}
		} else if d.VideoURL != "" {
			items = append(items, mediaItem{"video", d.VideoURL})
		}
		items = appendURL(items, "audio", d.AudioURL)
		items = appendURL(items, "thumbnail", d.CoverURL)

	case "instagram":
		d, err := instagram.FetchInstagramDataWithFallback(ctx, pageURL)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, fmt.Errorf("data instagram kosong")
		}
		items = appendURL(items, "video", d.VideoURL)
		items = appendURL(items, "audio", d.AudioURL)
		for _, u := range d.ImageURLs {
			items = append(items, mediaItem{"foto", u})
		}
		items = appendURL(items, "thumbnail", d.CoverURL)

	case "facebook":
		d, err := facebook.FetchFacebookWithFallback(ctx, zap.NewNop(), pageURL)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, fmt.Errorf("data facebook kosong")
		}
		items = appendURL(items, "video", d.VidioURL)
		items = appendURL(items, "audio", d.AudioURL)
		items = appendURL(items, "thumbnail", d.CoverURL)

	default:
		return nil, fmt.Errorf("platform %q belum didukung urlprobe", platform)
	}

	return items, nil
}

// appendURL menambah item hanya kalau URL-nya tidak kosong.
func appendURL(items []mediaItem, kind, u string) []mediaItem {
	if strings.TrimSpace(u) == "" {
		return items
	}
	return append(items, mediaItem{kind, u})
}

// probePlain mengambil header respons memakai net/http biasa.
func probePlain(c *http.Client, rawURL string) (*probeResult, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", probeUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Range", "bytes=0-4095")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))
	return &probeResult{status: resp.StatusCode, proto: resp.Proto, header: resp.Header, body: body}, nil
}

// probeCloak mengambil header respons memakai httpcloak, client yang dipakai
// bot untuk mengunduh media.
func probeCloak(c *client.Client, rawURL string, timeout time.Duration) (*probeResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	resp, err := c.Do(ctx, &client.Request{
		Method: http.MethodGet,
		URL:    rawURL,
		Headers: map[string][]string{
			"Accept": {"*/*"},
			"Range":  {"bytes=0-4095"},
		},
		FetchMode: client.FetchModeNoCors,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))
	// httpcloak menyimpan nama header apa adanya (biasanya huruf kecil),
	// sedangkan http.Header.Get mencari kunci bentuk kanonik. Kanonikalisasi
	// dulu supaya "cf-ray" tetap ketemu saat diminta "Cf-Ray".
	header := make(http.Header, len(resp.Headers))
	for k, vs := range resp.Headers {
		header[http.CanonicalHeaderKey(k)] = vs
	}
	return &probeResult{
		status: resp.StatusCode,
		proto:  resp.Protocol,
		header: header,
		body:   body,
	}, nil
}

// summary merangkum header yang penting untuk diagnosis Cloudflare.
func (r *probeResult) summary() string {
	h := r.header
	pick := func(k string) string {
		if v := h.Get(k); v != "" {
			return v
		}
		return "-"
	}
	return fmt.Sprintf("status=%d ct=%q len=%q server=%q cf-ray=%q cf-mitigated=%q cf-cache=%q loc=%q proto=%q",
		r.status,
		pick("Content-Type"),
		pick("Content-Length"),
		pick("Server"),
		pick("Cf-Ray"),
		pick("Cf-Mitigated"),
		pick("Cf-Cache-Status"),
		pick("Location"),
		r.proto,
	)
}

// verdict menyimpulkan apakah respons berupa media sehat, challenge
// Cloudflare, atau kegagalan lain.
func (r *probeResult) verdict() string {
	ct := strings.ToLower(r.header.Get("Content-Type"))
	isMedia := strings.HasPrefix(ct, "video/") ||
		strings.HasPrefix(ct, "audio/") ||
		strings.HasPrefix(ct, "image/")

	viaCloudflare := r.header.Get("Cf-Ray") != "" ||
		strings.Contains(strings.ToLower(r.header.Get("Server")), "cloudflare")

	cfNote := ""
	if viaCloudflare {
		cfNote = " (via Cloudflare)"
	}

	// Cf-Mitigated: challenge adalah sinyal paling tegas.
	if strings.EqualFold(r.header.Get("Cf-Mitigated"), "challenge") {
		return "CF CHALLENGE" + cfNote
	}

	// Body hanya diperiksa untuk respons non-media supaya isi biner tidak
	// dianggap halaman challenge.
	if !isMedia {
		body := strings.ToLower(string(r.body))
		for _, m := range challengeMarkers {
			if strings.Contains(body, m) {
				return fmt.Sprintf("CF CHALLENGE%s (penanda body %q)", cfNote, m)
			}
		}
	}

	switch {
	case isMedia && (r.status == http.StatusOK || r.status == http.StatusPartialContent):
		return "MEDIA OK" + cfNote
	case r.status == http.StatusPartialContent:
		// Server mengabaikan Range tetapi tetap membalas sebagian body dengan
		// Content-Type generik (mis. application/octet-stream untuk video).
		return "MEDIA OK (206, ct generik)" + cfNote
	case r.status >= 300 && r.status < 400:
		return "REDIRECT ke " + r.header.Get("Location")
	case r.status == http.StatusForbidden || r.status == http.StatusServiceUnavailable || r.status == http.StatusTooManyRequests:
		if viaCloudflare {
			return fmt.Sprintf("DITOLAK%s status %d", cfNote, r.status)
		}
		return fmt.Sprintf("DITOLAK status %d", r.status)
	default:
		return fmt.Sprintf("LAIN status %d", r.status)
	}
}

// platformFromURL menebak platform dari domain URL.
func platformFromURL(raw string) string {
	u := strings.ToLower(raw)
	switch {
	case strings.Contains(u, "tiktok.com"):
		return "tiktok"
	case strings.Contains(u, "instagram.com"):
		return "instagram"
	case strings.Contains(u, "facebook.com"), strings.Contains(u, "fb.watch"), strings.Contains(u, "fb.gg"):
		return "facebook"
	case strings.Contains(u, "twitter.com"), strings.Contains(u, "x.com"):
		return "twitter"
	}
	return ""
}

// oneLine merapikan pesan error agar muat satu baris.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return shorten(s, 200)
}

// shorten memotong teks panjang dengan tanda elipsis.
func shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
