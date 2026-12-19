package commands

import (
	"context"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message"
	htmlparser "github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"kometika-lite/internal/media"
)

// autoDeleteNoticeDelay adalah umur pesan error/peringatan di chat sebelum
// dihapus otomatis, supaya chat tetap bersih.
const autoDeleteNoticeDelay = 30 * time.Second

// isTransientNotice menandai pesan error/peringatan yang tidak perlu menetap
// di chat. Semua notifikasi di bot ini memakai awalan ❌ atau ⚠️.
func isTransientNotice(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "❌") || strings.HasPrefix(t, "⚠️")
}

// scheduleDelete menghapus satu pesan setelah delay tanpa menahan pemanggil.
func scheduleDelete(client *tg.Client, peer tg.InputPeerClass, msgID int) {
	if client == nil || peer == nil || msgID == 0 {
		return
	}
	safeGo("auto-delete-notice", func() {
		time.Sleep(autoDeleteNoticeDelay)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := deleteGroupMessage(ctx, client, peer, msgID); err != nil {
			zap.L().Warn("Gagal menghapus pesan notifikasi",
				zap.Int("msg_id", msgID), zap.Error(err))
		}
	})
}

// scheduleDeleteUpdates mengambil message ID dari hasil kirim lalu menjadwalkan
// penghapusannya. Aman dipanggil dengan updates nil.
func scheduleDeleteUpdates(client *tg.Client, peer tg.InputPeerClass, updates tg.UpdatesClass) {
	if updates == nil {
		return
	}
	msgID, err := media.ExtractMessageID(updates)
	if err != nil {
		return
	}
	scheduleDelete(client, peer, msgID)
}

// sendAutoDeleteText mengirim teks lalu menghapusnya otomatis.
func sendAutoDeleteText(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, text string) {
	sender := message.NewSender(client)
	updates, err := sender.To(peer).Text(ctx, text)
	if err != nil {
		zap.L().Warn("Gagal mengirim pesan notifikasi", zap.Error(err))
		return
	}
	scheduleDeleteUpdates(client, peer, updates)
}

// SendAutoDeleteText seperti sendAutoDeleteText tetapi diekspor untuk
// dipakai main (notifikasi di luar paket commands).
func SendAutoDeleteText(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, text string) {
	sendAutoDeleteText(ctx, client, peer, text)
}

// replyAutoDelete mengirim balasan lalu menghapusnya otomatis.
func replyAutoDelete(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, replyToMsgID int, text string) {
	sender := message.NewSender(client)
	updates, err := sender.To(peer).Reply(replyToMsgID).Text(ctx, text)
	if err != nil {
		zap.L().Warn("Gagal mengirim balasan notifikasi", zap.Error(err))
		return
	}
	scheduleDeleteUpdates(client, peer, updates)
}

// sendAutoDeleteHTML mengirim notifikasi HTML lalu menghapusnya otomatis.
func sendAutoDeleteHTML(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, htmlText string) {
	sender := message.NewSender(client)
	updates, err := sender.To(peer).StyledText(ctx, htmlparser.String(nil, htmlText))
	if err != nil {
		zap.L().Warn("Gagal mengirim notifikasi HTML", zap.Error(err))
		return
	}
	scheduleDeleteUpdates(client, peer, updates)
}

// scheduleGuestCleanup meringkas pesan guest inline setelah delay.
// Pesan inline tidak punya peer/akses chat sehingga tidak bisa dihapus lewat
// messages.deleteMessages; yang bisa dilakukan adalah mengganti teks error
// panjang dengan versi pendek agar tidak menumpuk di chat.
func scheduleGuestCleanup(client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, text string) {
	if client == nil || inlineMsgID == nil {
		return
	}
	short := shortNotice(text)
	if short == "" || short == text {
		return
	}
	safeGo("guest-cleanup", func() {
		time.Sleep(autoDeleteNoticeDelay)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		editGuestInlineTextRaw(ctx, client, inlineMsgID, short)
	})
}

// shortNotice meringkas notifikasi error menjadi baris pertama tanpa detail
// teknis setelah tanda ":".
func shortNotice(text string) string {
	first := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	if idx := strings.Index(first, ":"); idx > 0 {
		first = strings.TrimSpace(first[:idx])
	}
	const maxRunes = 120
	r := []rune(first)
	if len(r) > maxRunes {
		first = string(r[:maxRunes]) + "..."
	}
	return first
}
