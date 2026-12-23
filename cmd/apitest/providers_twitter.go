package main

import (
	"context"
	"fmt"

	"kometika-lite/internal/api/twiter"
)

// twitterProviders mendaftar semua API X/Twitter yang dipakai bot,
// urutannya sama dengan orchestrator di internal/api/twiter/api_twiter_fallback.go.
func twitterProviders() []provider {
	wrap := func(name string, fn func(ctx context.Context, u string) (*twiter.TwitterUniversalData, error)) provider {
		return provider{name: name, run: func(u string) (int, string, error) {
			d, err := fn(contextBackdrop(), u)
			if err != nil {
				return 0, "", err
			}
			m, det := twitterMedia(d)
			return m, det, nil
		}}
	}

	return []provider{
		wrap("FXTwitter API", twiter.FetchTweetData),
		wrap("Siputzx API", twiter.ScrapeTwitter),
		{name: "fallback (orchestrator)", run: func(u string) (int, string, error) {
			d, err := twiter.FetchTwitterWithFallback(contextBackdrop(), u)
			if err != nil {
				return 0, "", err
			}
			m, det := twitterMedia(d)
			return m, det, nil
		}},
	}
}

// twitterMedia menghitung media pada hasil X/Twitter. DownloadURL sering
// berisi URL yang sama dengan VideoURL, jadi hanya dihitung sekali.
func twitterMedia(d *twiter.TwitterUniversalData) (int, string) {
	if d == nil {
		return 0, "data kosong"
	}

	n := 0
	var parts []string

	switch {
	case len(d.ImageURLs) > 0:
		n = len(d.ImageURLs)
		parts = append(parts, fmt.Sprintf("img=%d", n))
	case d.VideoURL != "":
		n = 1
		parts = append(parts, "video")
	case d.DownloadURL != "":
		n = 1
		parts = append(parts, "download")
	}
	if d.MediaType != "" {
		parts = append(parts, "type="+d.MediaType)
	}
	if d.CoverURL != "" {
		parts = append(parts, "cover")
	}

	return n, mediaParts(parts)
}
