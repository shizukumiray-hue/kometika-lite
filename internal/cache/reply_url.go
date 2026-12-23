package cache

import (
	"container/list"
	"sync"
	"time"
)

/*━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
  REPLY URL CACHE
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━*/

// Cache ini menyimpan URL dari pesan grup terakhir supaya saat pesan itu
// di-reply sambil men-tag bot, URL-nya masih bisa ditemukan. Update reply
// hanya membawa ID pesan, bukan isi pesan yang dibalas.
//
// Yang disimpan hanya satu URL pendek per pesan (bukan pesan utuh), dengan
// TTL dan batas ukuran total, sehingga pemakaian RAM tetap kecil.

const (
	// ReplyURLTTL adalah umur maksimal satu catatan URL di memori.
	ReplyURLTTL = 30 * time.Minute

	// replyURLCostOverhead adalah perkiraan biaya tetap per entry di luar
	// panjang URL: key (16 byte), header string, pointer list, dan overhead map.
	replyURLCostOverhead = 128
)

// replyURLMaxBytes adalah batas total perkiraan memori cache (25 MB).
// Dibuat var agar bisa dikecilkan saat pengujian.
var replyURLMaxBytes int64 = 25 << 20

// replyURLNow dipisah dari time.Now agar TTL bisa diuji tanpa menunggu.
var replyURLNow = time.Now

type replyURLKey struct {
	chatID int64
	msgID  int
}

type replyURLItem struct {
	key       replyURLKey
	url       string
	expiresAt time.Time
	cost      int64
}

var (
	replyURLMu    sync.Mutex
	replyURLStore = make(map[replyURLKey]*list.Element)
	replyURLOrder = list.New() // front = paling baru dipakai (LRU)
	replyURLBytes int64
)

// SetReplyURL mencatat URL dari sebuah pesan grup. Entry paling lama otomatis
// dibuang ketika batas ukuran total terlampaui.
func SetReplyURL(chatID int64, msgID int, url string) {
	if chatID == 0 || msgID == 0 || url == "" {
		return
	}
	key := replyURLKey{chatID: chatID, msgID: msgID}
	cost := int64(len(url)) + replyURLCostOverhead

	replyURLMu.Lock()
	defer replyURLMu.Unlock()

	if elem, ok := replyURLStore[key]; ok {
		removeReplyURLElem(elem)
	}

	item := &replyURLItem{
		key:       key,
		url:       url,
		expiresAt: replyURLNow().Add(ReplyURLTTL),
		cost:      cost,
	}
	replyURLStore[key] = replyURLOrder.PushFront(item)
	replyURLBytes += cost

	for replyURLBytes > replyURLMaxBytes {
		oldest := replyURLOrder.Back()
		if oldest == nil {
			break
		}
		removeReplyURLElem(oldest)
	}
}

// GetReplyURL mengambil URL untuk pesan tertentu. Entry kedaluwarsa dihapus
// dan dianggap tidak ada.
func GetReplyURL(chatID int64, msgID int) (string, bool) {
	key := replyURLKey{chatID: chatID, msgID: msgID}

	replyURLMu.Lock()
	defer replyURLMu.Unlock()

	elem, ok := replyURLStore[key]
	if !ok {
		return "", false
	}

	item := elem.Value.(*replyURLItem)
	if replyURLNow().After(item.expiresAt) {
		removeReplyURLElem(elem)
		return "", false
	}

	replyURLOrder.MoveToFront(elem)
	return item.url, true
}

// ReplyURLStats mengembalikan jumlah entry dan perkiraan pemakaian memori.
func ReplyURLStats() (entries int, bytes int64) {
	replyURLMu.Lock()
	defer replyURLMu.Unlock()
	return replyURLOrder.Len(), replyURLBytes
}

// removeReplyURLElem menghapus satu entry. Pemanggil wajib memegang lock.
func removeReplyURLElem(elem *list.Element) {
	item := elem.Value.(*replyURLItem)
	delete(replyURLStore, item.key)
	replyURLBytes -= item.cost
	replyURLOrder.Remove(elem)
}

// pruneReplyURLs membuang semua entry yang sudah kedaluwarsa.
// Dipanggil oleh janitor berkala.
func pruneReplyURLs() {
	now := replyURLNow()

	replyURLMu.Lock()
	defer replyURLMu.Unlock()

	for elem := replyURLOrder.Back(); elem != nil; {
		prev := elem.Prev()
		if now.After(elem.Value.(*replyURLItem).expiresAt) {
			removeReplyURLElem(elem)
		}
		elem = prev
	}
}
