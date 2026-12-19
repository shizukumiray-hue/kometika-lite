package commands

import (
	"context"
	"os"
	"time"

	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"

	"kometika-lite/internal/media"
)

// helpText dipisah dari fungsi supaya bisa dipakai ulang oleh /start (tombol
// "Panduan") tanpa menduplikasi teks.
const helpText = `<b>🛠 Panduan Penggunaan Kometika Lite Bot</b>

<b>🚀 Platform yang Didukung:</b>
• <b>TikTok</b> (Video No-Watermark, Album Foto, Audio)
• <b>Instagram</b> (Reels, Post Carousel, Story)
• <b>Facebook</b> (Video/Reels SD & HD)
• <b>Twitter / X</b> (Video, Foto)
• <b>Terabox</b> (Direct Link Video/File)
• <b>MediaFire</b> (Direct File Download)

<b>⌨️ Perintah yang Tersedia:</b>
• <code>/dl [url]</code> - Unduh link media di grup
• <code>/ping</code> - Cek respons bot
• <code>/uptime</code> - Cek status monitoring server (Owner only)
• <code>/speedtest</code> - Uji kecepatan jaringan server bot
• <code>/goroutine</code> - Cek status runtime go (DM only)
• <code>/getid</code> - Cek ID user / grup / channel (Owner only)
• <code>/fiture</code> atau <code>/status</code> - Cek status toggle fitur
• <code>/on [fitur]</code> / <code>/off [fitur]</code> - Aktifkan/Nonaktifkan fitur (Owner only)
• <code>/guestmode [on|off|toggle|status]</code> - Pengaturan Guest Mode (Owner only)
• <code>/getlog</code> - Unduh log server bot (Owner DM only)
• <code>/menu</code> - Daftar lengkap semua fitur (Owner only)

💡 <i><b>Catatan:</b> Di Private Chat, cukup kirim link secara langsung.</i>
`

// helpMarkup membangun inline keyboard panduan.
// OWNER_ID dipakai untuk tombol "Hubungi Admin" (link tg://user).
func helpMarkup() tg.ReplyMarkupClass {
	ownerID := os.Getenv("OWNER_ID")
	return markup.InlineKeyboard(
		markup.InlineButtonRow(
			markup.URL("💬 Hubungi Admin", "tg://user?id="+ownerID, markup.StyleBgPrimary()),
		),
	)
}

// SendHelpToPeer mengirim pesan panduan ke peer mana pun.
//
// Diekstrak dari HandleHelpCommand supaya handler callback (tombol "Panduan"
// di /start) bisa memakai teks & tombol yang sama tanpa memalsukan objek
// tg.Message. replyToMsgID <= 0 berarti kirim sebagai pesan baru.
func SendHelpToPeer(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, replyToMsgID int, logger *zap.Logger) error {
	req := message.NewSender(client).To(peer)
	// Reply() adalah method milik embedded *message.Builder dan mengembalikan
	// *message.Builder, bukan *message.RequestBuilder. Ambil pointer ke
	// embedded Builder-nya supaya bisa di-assign ulang.
	builder := &req.Builder
	if replyToMsgID > 0 {
		builder = builder.Reply(replyToMsgID)
	}

	upd, err := builder.Markup(helpMarkup()).StyledText(ctx, html.String(nil, helpText))
	if err != nil {
		logger.Warn("Gagal mengirim panduan HTML, fallback ke plain text", zap.Error(err))
		plain := "🛠 Panduan Kometika Lite\n\n" +
			"Platform: TikTok, Instagram, Facebook, Twitter/X, TeraBox, MediaFire.\n\n" +
			"• Private chat: kirim link langsung.\n" +
			"• Grup / forum: .dl <link>\n" +
			"• Cek fitur: /fiture\n" +
			"• Bantuan lain: /help"
		upd, err = builder.Text(ctx, plain)
		if err != nil {
			logger.Error("Gagal mengirim pesan panduan", zap.Error(err))
			return err
		}
	}

	if msgID, errExt := media.ExtractMessageID(upd); errExt == nil && msgID != 0 {
		safeGo("help-cleanup", func() { scheduleHelpButtonCleanup(client, peer, msgID, logger) })
	}
	return nil
}

func HandleHelpCommand(ctx context.Context, client *tg.Client, msg *tg.Message, entities tg.Entities, user *tg.User, logger *zap.Logger) error {
	peer, err := GetPeerFromMessage(ctx, client, msg, entities)
	if err != nil || peer == nil {
		logger.Error("Gagal dapatkan peer untuk command help", zap.Error(err))
		return err
	}
	return SendHelpToPeer(ctx, client, peer, msg.ID, logger)
}

func scheduleHelpButtonCleanup(client *tg.Client, peer tg.InputPeerClass, msgID int, logger *zap.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	select {
	case <-time.After(5 * time.Minute):
		editCtx, editCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer editCancel()

		for {
			_, err := client.MessagesEditMessage(editCtx, &tg.MessagesEditMessageRequest{
				Peer:        peer,
				ID:          msgID,
				ReplyMarkup: &tg.ReplyKeyboardHide{},
			})

			if err != nil {
				if d, ok := tgerr.AsFloodWait(err); ok {
					logger.Warn("FloodWait saat hapus tombol help", zap.Duration("wait", d))
					select {
					case <-time.After(d + time.Second):
						continue
					case <-editCtx.Done():
						logger.Warn("Gagal menghapus tombol help (timeout)")
						return
					}
				}
				logger.Warn("Gagal menghapus tombol help", zap.Error(err))
				return
			}
			logger.Info("Tombol menu help dihapus otomatis", zap.Int("msg_id", msgID))
			break
		}
	case <-ctx.Done():
		return
	}
}
