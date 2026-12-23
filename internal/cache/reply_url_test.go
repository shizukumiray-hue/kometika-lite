package cache

import (
	"container/list"
	"testing"
	"time"
)

// resetReplyURLCache mengosongkan cache dan mengembalikan setelan global
// setelah test selesai.
func resetReplyURLCache(t *testing.T) {
	t.Helper()

	oldMax := replyURLMaxBytes
	oldNow := replyURLNow

	replyURLMu.Lock()
	replyURLStore = make(map[replyURLKey]*list.Element)
	replyURLOrder = list.New()
	replyURLBytes = 0
	replyURLMu.Unlock()

	t.Cleanup(func() {
		replyURLMaxBytes = oldMax
		replyURLNow = oldNow
		replyURLMu.Lock()
		replyURLStore = make(map[replyURLKey]*list.Element)
		replyURLOrder = list.New()
		replyURLBytes = 0
		replyURLMu.Unlock()
	})
}

func TestReplyURLSetGet(t *testing.T) {
	resetReplyURLCache(t)

	SetReplyURL(100, 7, "https://vm.tiktok.com/abc")

	url, ok := GetReplyURL(100, 7)
	if !ok || url != "https://vm.tiktok.com/abc" {
		t.Fatalf("GetReplyURL = %q, %v; want URL, true", url, ok)
	}

	// chat lain dengan msgID sama tidak boleh cocok
	if _, ok := GetReplyURL(200, 7); ok {
		t.Fatal("entry bocor antar chat")
	}
	if _, ok := GetReplyURL(100, 8); ok {
		t.Fatal("msgID lain seharusnya tidak ada")
	}
}

func TestReplyURLExpires(t *testing.T) {
	resetReplyURLCache(t)

	now := time.Unix(1_700_000_000, 0)
	replyURLNow = func() time.Time { return now }

	SetReplyURL(100, 7, "https://tiktok.com/x")
	now = now.Add(ReplyURLTTL + time.Second)

	if _, ok := GetReplyURL(100, 7); ok {
		t.Fatal("entry seharusnya sudah kedaluwarsa")
	}
	if entries, bytes := ReplyURLStats(); entries != 0 || bytes != 0 {
		t.Fatalf("stats = %d entry, %d byte; want 0, 0", entries, bytes)
	}
}

func TestReplyURLEvictsOldestWhenFull(t *testing.T) {
	resetReplyURLCache(t)

	// Satu entry = panjang URL + overhead (128). Dengan 3 URL 2 karakter,
	// batas 300 byte hanya cukup untuk 2 entry.
	replyURLMaxBytes = 300

	SetReplyURL(1, 1, "aa")
	SetReplyURL(1, 2, "bb")
	SetReplyURL(1, 3, "cc")

	if _, ok := GetReplyURL(1, 1); ok {
		t.Fatal("entry paling lama seharusnya dibuang")
	}
	if _, ok := GetReplyURL(1, 3); !ok {
		t.Fatal("entry terbaru seharusnya ada")
	}

	entries, bytes := ReplyURLStats()
	if entries != 2 {
		t.Fatalf("entries = %d; want 2", entries)
	}
	if bytes > replyURLMaxBytes {
		t.Fatalf("bytes = %d melebihi batas %d", bytes, replyURLMaxBytes)
	}
}

func TestReplyURLKeepsRecentlyUsed(t *testing.T) {
	resetReplyURLCache(t)
	replyURLMaxBytes = 300

	SetReplyURL(1, 1, "aa")
	SetReplyURL(1, 2, "bb")

	// Pakai entry 1 lagi -> posisinya jadi paling baru, entry 2 jadi paling lama.
	if _, ok := GetReplyURL(1, 1); !ok {
		t.Fatal("entry 1 seharusnya ada")
	}

	SetReplyURL(1, 3, "cc")

	if _, ok := GetReplyURL(1, 2); ok {
		t.Fatal("entry 2 (paling lama dipakai) seharusnya dibuang")
	}
	if _, ok := GetReplyURL(1, 1); !ok {
		t.Fatal("entry 1 seharusnya tetap ada karena baru dipakai")
	}
}

func TestReplyURLOverwriteDoesNotGrow(t *testing.T) {
	resetReplyURLCache(t)

	SetReplyURL(1, 1, "https://tiktok.com/a")
	SetReplyURL(1, 1, "https://tiktok.com/b")

	if entries, _ := ReplyURLStats(); entries != 1 {
		t.Fatalf("entries = %d; want 1", entries)
	}
	if url, _ := GetReplyURL(1, 1); url != "https://tiktok.com/b" {
		t.Fatalf("url = %q; want URL terbaru", url)
	}
}

func TestReplyURLPruneExpired(t *testing.T) {
	resetReplyURLCache(t)

	now := time.Unix(1_700_000_000, 0)
	replyURLNow = func() time.Time { return now }

	SetReplyURL(1, 1, "aa")
	now = now.Add(ReplyURLTTL + time.Minute)
	SetReplyURL(1, 2, "bb") // masih segar

	pruneReplyURLs()

	entries, _ := ReplyURLStats()
	if entries != 1 {
		t.Fatalf("entries = %d; want 1", entries)
	}
	if _, ok := GetReplyURL(1, 2); !ok {
		t.Fatal("entry segar tidak boleh ikut terhapus")
	}
}

func TestReplyURLRejectsEmptyInput(t *testing.T) {
	resetReplyURLCache(t)

	SetReplyURL(0, 1, "aa")
	SetReplyURL(1, 0, "aa")
	SetReplyURL(1, 1, "")

	if entries, _ := ReplyURLStats(); entries != 0 {
		t.Fatalf("entries = %d; want 0", entries)
	}
}
