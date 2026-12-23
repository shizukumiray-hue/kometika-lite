package main

import "strings"

// sampleURLs adalah contoh URL dari catatan /home/daisy/mayumi/FolData/URL.md.
// Urutan sengaja menaruh video/reel lebih dulu karena kasus itu yang paling
// sering gagal, sedangkan foto diuji lewat -all-urls.
var sampleURLs = map[string][]string{
	"tiktok": {
		"https://vm.tiktok.com/ZSGnjNmc5/", // video (diverifikasi hidup 2026-12-22)
		// TODO: sampel foto/video lain masih mati (ZS9FJ5sVrpjmf-NqpNj, ZS9NqDsB4nrxy-EGWZx,
		// ZS9FRBrmvfGw5-fxbx3, ZS9YYPErkNn8t-POMiq) - tambahkan URL baru yang masih hidup.
	},
	"instagram": {
		"https://www.instagram.com/reel/DX_Q5BdpIjt/?igsh=MWh6NDd5MHdyZmVraQ==",          // video
		"https://www.instagram.com/p/DWVTj-PCiNy/?img_index=1&igsh=MWh4MjRzNXN0YTJ4aQ==", // foto
		"https://www.instagram.com/reel/DX6wl1MxTE5/?igsh=MWNuMGZvZDJxbzRlNQ==",
		"https://www.instagram.com/reel/DXNcRBcj46M/?igsh=cmFzNnI4Nm94bHR",
		"https://www.instagram.com/reel/DYJro8bP8fQ/?igsh=cXE1eHgybGM2bm9x",
		"https://www.instagram.com/reel/DXlALdCCUUq/?igsh=MWcyOHU1MTV5NnFhdw==",
		"https://www.instagram.com/reel/DYIibHKMFMl/?igsh=MTcwMmJ0NDlvbXJmZQ==",
	},
	"facebook": {
		"https://www.facebook.com/share/r/1Duki14gfu/",
		"https://www.facebook.com/share/r/18ffBoGnJB/",
		"https://www.facebook.com/share/r/1AfSjSM1L2/",
	},
	"twitter": {
		"https://x.com/jokowi/status/2041817720711475645?s=20",  // video
		"https://x.com/prabowo/status/2044939845160824925?s=20", // foto
	},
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
