package main

import (
	"fmt"

	"go.uber.org/zap"

	"kometika-lite/internal/api/tiktok"
)

// tiktokProviders mendaftar semua API TikTok yang dipakai bot, urutannya sama
// dengan orchestrator di internal/api/tiktok/api_tiktok_callback.go.
func tiktokProviders() []provider {
	wrap := func(name string, fn func(string) (*tiktok.UniversalTikTokData, error)) provider {
		return provider{name: name, run: func(u string) (int, string, error) {
			d, err := fn(u)
			if err != nil {
				return 0, "", err
			}
			m, det := tiktokMedia(d)
			return m, det, nil
		}}
	}

	return []provider{
		wrap("MusicallDown", tiktok.FetchMusicallDown),
		wrap("Ssstik", tiktok.ScrapeTikTokUniversal),
		wrap("TikWM", tiktok.FetchTikWM),
		wrap("TikTokDowns", tiktok.FetchTikTokDowns),
		{name: "fallback (orchestrator)", run: func(u string) (int, string, error) {
			d, stream, err := tiktok.FetchTikTokDataWithFallback(contextBackdrop(), zap.NewNop(), u, nil)
			if stream != nil {
				_ = stream.Close()
			}
			if err != nil {
				return 0, "", err
			}
			m, det := tiktokMedia(d)
			return m, det, nil
		}},
	}
}

// tiktokMedia menghitung media pada hasil TikTok.
func tiktokMedia(d *tiktok.UniversalTikTokData) (int, string) {
	if d == nil {
		return 0, "data kosong"
	}

	n := 0
	var parts []string

	if d.IsAlbum {
		if len(d.ImageURLs) > 0 {
			n += len(d.ImageURLs)
			parts = append(parts, fmt.Sprintf("album img=%d", len(d.ImageURLs)))
		}
	} else if d.VideoURL != "" {
		n++
		parts = append(parts, "video")
	}
	if d.AudioURL != "" {
		n++
		parts = append(parts, "audio")
	}
	if d.CoverURL != "" {
		parts = append(parts, "cover")
	}

	return n, mediaParts(parts)
}
