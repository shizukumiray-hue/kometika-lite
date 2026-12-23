package main

// providersFor mengembalikan daftar provider untuk satu platform.
func providersFor(platform string) []provider {
	switch platform {
	case "tiktok":
		return tiktokProviders()
	case "instagram":
		return instagramProviders()
	case "facebook":
		return facebookProviders()
	case "twitter":
		return twitterProviders()
	}
	return nil
}

// mediaParts menyusun detail ringkas dari bagian-bagian media yang ditemukan,
// mis. "video,audio" atau "img=3,cover".
func mediaParts(parts []string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			out += ","
		}
		out += p
	}
	if out == "" {
		return "tidak ada media"
	}
	return out
}
