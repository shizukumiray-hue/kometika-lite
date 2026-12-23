// Command apitest menguji API downloader media (TikTok, Instagram, Facebook, X)
// satu per satu untuk mengetahui provider mana yang masih aktif dan mana yang
// perlu diperbaiki.
//
// Contoh pemakaian:
//
//	go run ./cmd/apitest
//	go run ./cmd/apitest -platform instagram -all-urls
//	go run ./cmd/apitest -platform tiktok -url "https://vm.tiktok.com/ZS9FJ5sVrpjmf-NqpNj/"
//	go run ./cmd/apitest -platform all -json
//
// Daftar URL contoh diambil dari catatan /home/daisy/mayumi/FolData/URL.md
// (lihat samples.go).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// result adalah satu baris hasil pengujian satu provider untuk satu URL.
type result struct {
	Platform  string `json:"platform"`
	Provider  string `json:"provider"`
	URL       string `json:"url"`
	Status    string `json:"status"` // PASS, FAIL, TIMEOUT, SKIP
	LatencyMS int64  `json:"latency_ms"`
	Media     int    `json:"media"`
	Detail    string `json:"detail,omitempty"`
}

// provider adalah satu API downloader yang bisa diuji.
type provider struct {
	name string
	// skip (opsional) mengembalikan alasan jika provider tidak relevan
	// untuk URL tertentu, mis. provider story yang hanya menerima /stories/.
	skip func(url string) string
	// run menjalankan provider. media = jumlah media yang ditemukan,
	// detail = ringkasan media atau catatan tambahan.
	run func(url string) (media int, detail string, err error)
}

// stringList dipakai untuk flag yang boleh diulang (-url ... -url ...).
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// platformOrder menentukan urutan tampilan platform.
var platformOrder = []string{"tiktok", "instagram", "facebook", "twitter"}

// platformLabel adalah nama yang ditampilkan di tabel.
var platformLabel = map[string]string{
	"tiktok":    "tiktok",
	"instagram": "instagram",
	"facebook":  "facebook",
	"twitter":   "X (twitter)",
}

func main() {
	var urls stringList

	platformFlag := flag.String("platform", "all", "platform yang diuji: all atau daftar dipisah koma (tiktok,instagram,facebook,twitter)")
	allURLsFlag := flag.Bool("all-urls", false, "uji semua URL contoh, bukan hanya URL pertama per platform")
	timeoutFlag := flag.Duration("timeout", 45*time.Second, "batas waktu per provider")
	onlyFlag := flag.String("only", "", "filter nama provider (substring, dipisah koma)")
	jsonFlag := flag.Bool("json", false, "keluarkan hasil sebagai JSON")
	flag.Var(&urls, "url", "URL uji (bisa diulang); menimpa URL contoh untuk platform terkait")
	flag.Parse()

	selected, err := parsePlatforms(*platformFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}

	chosenURLs := make(map[string][]string, len(selected))
	for _, p := range selected {
		switch {
		case len(urls) > 0:
			chosenURLs[p] = filterURLsForPlatform(p, urls)
		case *allURLsFlag:
			chosenURLs[p] = sampleURLs[p]
		default:
			chosenURLs[p] = sampleURLs[p][:1]
		}
		if len(chosenURLs[p]) == 0 {
			fmt.Fprintf(os.Stderr, "peringatan: tidak ada URL untuk platform %s, dilewati\n", p)
		}
	}

	results := runAll(selected, chosenURLs, *onlyFlag, *timeoutFlag)

	if *jsonFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	printTable(results)
	printSummary(results)
}

// parsePlatforms mengubah flag -platform menjadi daftar platform valid.
func parsePlatforms(raw string) ([]string, error) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" || raw == "all" {
		return append([]string(nil), platformOrder...), nil
	}

	valid := make(map[string]bool, len(platformOrder))
	for _, p := range platformOrder {
		valid[p] = true
	}

	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !valid[p] {
			return nil, fmt.Errorf("platform %q tidak dikenal (pilihan: %s)", p, strings.Join(platformOrder, ", "))
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tidak ada platform yang dipilih")
	}
	return out, nil
}

// filterURLsForPlatform menyaring URL manual agar hanya milik platform terkait.
// URL manual untuk platform lain tetap dipakai saat platform itu diuji, jadi
// hasil filter bisa kosong untuk platform yang tidak diberi URL.
func filterURLsForPlatform(platform string, urls []string) []string {
	var out []string
	for _, u := range urls {
		if platformFromURL(u) == platform {
			out = append(out, u)
		}
	}
	return out
}

// runAll menjalankan semua provider untuk semua URL yang dipilih.
func runAll(platforms []string, urls map[string][]string, only string, timeout time.Duration) []result {
	var results []result

	for _, platform := range platforms {
		providers := providersFor(platform)
		for _, u := range urls[platform] {
			for _, p := range providers {
				if !matchesOnly(p.name, only) {
					continue
				}
				if p.skip != nil {
					if reason := p.skip(u); reason != "" {
						results = append(results, result{
							Platform: platform, Provider: p.name, URL: u,
							Status: "SKIP", Detail: reason,
						})
						continue
					}
				}

				start := time.Now()
				media, detail, err, timedOut := runWithTimeout(p.run, u, timeout)
				elapsed := time.Since(start)

				r := result{
					Platform:  platform,
					Provider:  p.name,
					URL:       u,
					LatencyMS: elapsed.Milliseconds(),
					Media:     media,
					Detail:    detail,
				}
				switch {
				case timedOut:
					r.Status = "TIMEOUT"
					r.Detail = err.Error()
				case err != nil:
					r.Status = "FAIL"
					r.Detail = oneLine(err.Error())
				case media == 0:
					r.Status = "FAIL"
					if r.Detail == "" {
						r.Detail = "API merespons tetapi tidak ada media"
					}
				default:
					r.Status = "PASS"
				}
				results = append(results, r)
			}
		}
	}

	return results
}

// runWithTimeout menjalankan provider dengan batas waktu. Provider yang lambat
// tidak bisa dibatalkan (kebanyakan tidak menerima context), jadi goroutine-nya
// dibiarkan selesai sendiri; proses tool tetap lanjut.
func runWithTimeout(fn func(string) (int, string, error), url string, timeout time.Duration) (media int, detail string, err error, timedOut bool) {
	type outcome struct {
		media  int
		detail string
		err    error
	}
	ch := make(chan outcome, 1)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{err: fmt.Errorf("panic: %v", r)}
			}
		}()
		m, d, e := fn(url)
		ch <- outcome{media: m, detail: d, err: e}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case o := <-ch:
		return o.media, o.detail, o.err, false
	case <-timer.C:
		return 0, "", fmt.Errorf("melebihi batas waktu %s", timeout), true
	}
}

// matchesOnly menerapkan filter -only (substring, tidak peka huruf besar/kecil).
func matchesOnly(name, only string) bool {
	only = strings.TrimSpace(only)
	if only == "" {
		return true
	}
	lower := strings.ToLower(name)
	for _, part := range strings.Split(strings.ToLower(only), ",") {
		if part = strings.TrimSpace(part); part != "" && strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

// oneLine merapikan pesan error agar muat dalam satu baris tabel.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const max = 160
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

func printTable(results []result) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "PLATFORM\tPROVIDER\tSTATUS\tLATENCY\tMEDIA\tDETAIL")
	for _, r := range results {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n",
			r.Platform, r.Provider, r.Status,
			(time.Duration(r.LatencyMS) * time.Millisecond).Round(time.Millisecond),
			r.Media, r.Detail)
	}
	_ = w.Flush()
}

func printSummary(results []result) {
	type counts struct{ pass, fail, timeout, skip int }

	perPlatform := make(map[string]*counts)
	var platforms []string
	for _, r := range results {
		c, ok := perPlatform[r.Platform]
		if !ok {
			c = &counts{}
			perPlatform[r.Platform] = c
			platforms = append(platforms, r.Platform)
		}
		switch r.Status {
		case "PASS":
			c.pass++
		case "FAIL":
			c.fail++
		case "TIMEOUT":
			c.timeout++
		case "SKIP":
			c.skip++
		}
	}
	sort.SliceStable(platforms, func(i, j int) bool {
		return platformIndex(platforms[i]) < platformIndex(platforms[j])
	})

	fmt.Println("\nRingkasan:")
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "  PLATFORM\tPASS\tFAIL\tTIMEOUT\tSKIP")
	for _, p := range platforms {
		c := perPlatform[p]
		_, _ = fmt.Fprintf(w, "  %s\t%d\t%d\t%d\t%d\n", platformLabel[p], c.pass, c.fail, c.timeout, c.skip)
	}
	_ = w.Flush()
}

func platformIndex(p string) int {
	for i, v := range platformOrder {
		if v == p {
			return i
		}
	}
	return len(platformOrder)
}

// contextBackdrop dipakai provider yang membutuhkan context (fallback).
func contextBackdrop() context.Context { return context.Background() }
