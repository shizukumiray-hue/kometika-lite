package terabox

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestTeraboxMayumiComponents(t *testing.T) {
	randStr, timeStr := teraboxGenerateRand()
	// randStr adalah hash SHA1 (hex) dari payload signature, jadi selalu 40 karakter.
	if len(randStr) != 40 {
		t.Errorf("teraboxGenerateRand randStr length = %d, expected 40 (SHA1 hex)", len(randStr))
	}
	if _, err := strconv.ParseInt(timeStr, 10, 64); err != nil {
		t.Errorf("teraboxGenerateRand timeStr bukan unix timestamp: %q", timeStr)
	}

	// Server lokal menggantikan terabox.com supaya test tidak bergantung jaringan.
	// Hanya /short yang di-redirect; path target harus balik 200 agar tidak loop.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/s/1a2b3c4d5e" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/s/1a2b3c4d5e", http.StatusFound)
	}))
	defer srv.Close()

	surl := teraboxExtractSurl(srv.URL+"/short", srv.Client())
	if surl != "1a2b3c4d5e" {
		t.Errorf("teraboxExtractSurl = %s, expected 1a2b3c4d5e", surl)
	}

	sizeStr := teraboxFormatFileSize(1048576)
	if sizeStr != "1.00 MB" {
		t.Errorf("teraboxFormatFileSize = %s, expected 1.00 MB", sizeStr)
	}
}
