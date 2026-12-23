package main

import (
	"go.uber.org/zap"

	"kometika-lite/internal/api/facebook"
)

// facebookProviders mendaftar semua API Facebook yang dipakai bot,
// urutannya sama dengan orchestrator di internal/api/facebook/api_facebook_fallback.go.
func facebookProviders() []provider {
	wrap := func(name string, fn func(string) (*facebook.FacebookUniversalVideoData, error)) provider {
		return provider{name: name, run: func(u string) (int, string, error) {
			d, err := fn(u)
			if err != nil {
				return 0, "", err
			}
			m, det := facebookMedia(d)
			return m, det, nil
		}}
	}

	return []provider{
		wrap("Get VidFB", facebook.FetchFacebookGetVidFB),
		wrap("Snapsave", facebook.FetchFacebookSnapsave),
		wrap("FGet Io", facebook.FetchFacebookFGet),
		wrap("FlyDev", facebook.FetchFacebookFlyDev),
		wrap("Facebook Vercel", facebook.FetchFacebookVercel),
		wrap("Siputzx", facebook.GetFacebookVideoData),
		{name: "fallback (orchestrator)", run: func(u string) (int, string, error) {
			d, err := facebook.FetchFacebookWithFallback(contextBackdrop(), zap.NewNop(), u)
			if err != nil {
				return 0, "", err
			}
			m, det := facebookMedia(d)
			return m, det, nil
		}},
	}
}

// facebookMedia menghitung media pada hasil Facebook.
func facebookMedia(d *facebook.FacebookUniversalVideoData) (int, string) {
	if d == nil {
		return 0, "data kosong"
	}

	n := 0
	var parts []string

	if d.VidioURL != "" {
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
