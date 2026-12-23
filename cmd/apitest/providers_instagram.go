package main

import (
	"fmt"

	"kometika-lite/internal/api/instagram"
)

// instagramProviders mendaftar semua API Instagram yang dipakai bot,
// urutannya sama dengan orchestrator di internal/api/instagram/api_instagram_fallback.go.
func instagramProviders() []provider {
	wrap := func(name string, fn func(string) (*instagram.UniversalInstagramData, error)) provider {
		return provider{name: name, run: func(u string) (int, string, error) {
			d, err := fn(u)
			if err != nil {
				return 0, "", err
			}
			m, det := instagramMedia(d)
			return m, det, nil
		}}
	}

	return []provider{
		wrap("FastVidioSave", instagram.FetchFastVidioSave),
		wrap("Download Gram ORG", instagram.FetchInstagramFromDownloadGram),
		wrap("Downr Downloader", instagram.FetchDownr),
		wrap("FSave", instagram.FetchInstagramFSave),
		{name: "fallback (orchestrator)", run: func(u string) (int, string, error) {
			d, err := instagram.FetchInstagramDataWithFallback(contextBackdrop(), u)
			if err != nil {
				return 0, "", err
			}
			m, det := instagramMedia(d)
			return m, det, nil
		}},
	}
}

// instagramMedia menghitung media pada hasil Instagram.
func instagramMedia(d *instagram.UniversalInstagramData) (int, string) {
	if d == nil {
		return 0, "data kosong"
	}

	n := 0
	var parts []string

	if d.VideoURL != "" {
		n++
		parts = append(parts, "video")
	}
	if d.AudioURL != "" {
		n++
		parts = append(parts, "audio")
	}
	if len(d.ImageURLs) > 0 {
		n += len(d.ImageURLs)
		parts = append(parts, fmt.Sprintf("img=%d", len(d.ImageURLs)))
	}
	if d.CoverURL != "" {
		parts = append(parts, "cover")
	}

	return n, mediaParts(parts)
}
