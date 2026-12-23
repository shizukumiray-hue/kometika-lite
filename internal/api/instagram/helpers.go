package instagram

import (
	"hash/crc32"
	"regexp"
	"strconv"
	"strings"
)

var (
	igShortcodeRe = regexp.MustCompile(`(?:/p/|/reel/|/tv/)([A-Za-z0-9_-]+)`)
	igSpaceRe     = regexp.MustCompile(`\s+`)
)

// extractShortcode mengambil shortcode Instagram dari URL (mendukung /p/, /reel/, /tv/).
func extractShortcode(rawURL string) string {
	matches := igShortcodeRe.FindStringSubmatch(rawURL)
	if len(matches) > 1 {
		return matches[1]
	}
	return ""
}

// generateNumericID menghasilkan ID numerik (string) dari shortcode menggunakan CRC32.
func generateNumericID(shortcode string) string {
	hash := crc32.ChecksumIEEE([]byte(shortcode))
	return strconv.FormatUint(uint64(hash), 10)
}

// cleanText membersihkan newline menjadi spasi dan menghapus spasi berlebih.
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = igSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}
