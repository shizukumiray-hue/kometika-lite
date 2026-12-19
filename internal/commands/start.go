package commands

import (
	"context"
	"fmt"
	stdhtml "html"
	"os"
	"strings"

	"github.com/gotd/td/telegram/message"
	gothml "github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
)

// startTemplate adalah tampilan /start.
//
// Versi lama terlalu panjang (menyebut prefix, contoh, dan semua platform
// sekaligus) sehingga di layar HP user harus scroll, dan teks HTML-nya tidak
// pernah di-escape nama user (nama berisi "<" bisa merusak parse entity).
//
// Versi ini: ringkas, ada tombol, dan pemisahan jelas antara chat pribadi dan
// grup. Detail lengkap dipindah ke tombol "Panduan" (lihat helpText).
const startTemplate = `<b>Halo, %s!</b> 👋
Saya <b>Kometika Lite</b> — downloader multi-platform yang jalan langsung di MTProto, tanpa server perantara.

<b>📥 Yang bisa saya ambil</b>
• TikTok — video, slide foto, audio
• Instagram — reel, post, carousel, story
• Facebook — video &amp; reel (SD/HD)
• Twitter / X — video &amp; foto
• TeraBox &amp; MediaFire — file langsung

<b>💬 Guest Mode</b>
Mention saya <code>@username_bot</code> di grup, reply ke pesan yang berisi link, saya akan unduh dan kirim hasilnya.

<b>📌 Cara pakai</b>
• <b>Chat pribadi:</b> kirim link saja, tanpa perintah
• <b>Grup / forum:</b> <code>.dl &lt;link&gt;</code> atau mention saya
• Bisa beberapa link sekaligus, maksimal 3 per pesan

<b>💡 Contoh</b> <code>.dl https://vt.tiktok.com/ZSxxxx/</code>

<i>Prefix perintah:</i> <code>.</code> <code>!</code> <code>/</code>`

func startMarkup() tg.ReplyMarkupClass {
	ownerID := os.Getenv("OWNER_ID")
	rows := []tg.KeyboardInlineButtonRow{
		markup.InlineButtonRow(
			markup.Callback("📖 Panduan", []byte("st_help"), markup.StyleBgPrimary()),
		),
	}
	if ownerID != "" {
		ownerURL := "tg://user?id=" + ownerID
		rows = append(rows, markup.InlineButtonRow(
			markup.URL("💬 Hubungi Admin", ownerURL, markup.StyleBgSuccess()),
		))
	}
	return markup.InlineKeyboard(rows...)
}

func HandleStart(ctx context.Context, tgClient *tg.Client, msg *tg.Message, entities tg.Entities, user *tg.User, logger *zap.Logger) error {
	peer, err := GetPeerFromMessage(ctx, tgClient, msg, entities)
	if err != nil {
		logger.Error("Gagal mendapatkan peer saat HandleStart", zap.Error(err))
		return err
	}

	var fullName string
	if user != nil {
		fullName = strings.TrimSpace(fmt.Sprintf("%s %s", user.FirstName, user.LastName))
	}
	if fullName == "" {
		fullName = "Pengguna"
	}

	// Nama user berasal dari Telegram dan bisa berisi karakter HTML, jadi wajib
	// di-escape sebelum masuk ke parser HTML gotd.
	htmlMsg := fmt.Sprintf(startTemplate, stdhtml.EscapeString(fullName))

	sender := message.NewSender(tgClient)
	_, err = sender.To(peer).Reply(msg.ID).Markup(startMarkup()).StyledText(ctx, gothml.String(nil, htmlMsg))
	if err != nil {
		logger.Warn("Gagal mengirim /start HTML, fallback ke plain text", zap.Error(err))
		plainMsg := fmt.Sprintf(
			"Halo, %s!\n\nKometika Lite siap mengunduh dari TikTok, Instagram, Facebook, Twitter/X, TeraBox, dan MediaFire.\n\n"+
				"• Chat pribadi: kirim link saja\n"+
				"• Grup / forum: .dl <link>\n\n"+
				"Detail perintah: /help",
			fullName,
		)
		_, err = sender.To(peer).Reply(msg.ID).Text(ctx, plainMsg)
	}

	return err
}
