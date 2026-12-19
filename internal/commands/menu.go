package commands

import (
	"context"
	"fmt"
	"strings"

	"github.com/gotd/td/telegram/message"
	htmlparser "github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"

	"kometika-lite/internal/config"
)

// featureDisplayName memetakan nama fitur internal ke label yang enak dibaca.
var featureDisplayName = map[string]string{
	"tiktok":     "TikTok",
	"instagram":  "Instagram",
	"facebook":   "Facebook",
	"twitter":    "Twitter / X",
	"terabox":    "Terabox",
	"mediafire":  "MediaFire",
	"guest_mode": "Guest Mode",
}

// featureAlias adalah alias yang diterima /on dan /off.
const featureAlias = "tiktok|tt · instagram|ig · facebook|fb · twitter|tw/x · terabox|tera · mediafire|mf · guest_mode|guest"

// HandleAdminMenuCommand menampilkan daftar lengkap fitur bot.
// Menu ini sengaja dibatasi untuk owner/root admin karena memuat
// seluruh perintah operasional dan status toggle.
func HandleAdminMenuCommand(
	ctx context.Context,
	client *tg.Client,
	msg *tg.Message,
	entities tg.Entities,
	user *tg.User,
	rootID int64,
	logger *zap.Logger,
) error {
	peer, err := GetPeerFromMessage(ctx, client, msg, entities)
	if err != nil || peer == nil {
		logger.Error("Gagal dapatkan peer untuk command menu", zap.Error(err))
		return err
	}

	msgSender := message.NewSender(client).To(peer).Reply(msg.ID)

	if user == nil || user.ID != rootID {
		updates, _ := msgSender.Text(ctx, "❌ Akses Ditolak.\nHanya Root Admin yang diizinkan menggunakan menu ini.")
		scheduleDeleteUpdates(client, peer, updates)
		return nil
	}

	_, err = msgSender.StyledText(ctx, htmlparser.String(nil, buildAdminMenuText()))
	return err
}

// buildAdminMenuText menyusun menu HTML dari katalog perintah dan
// status fitur yang sedang aktif. Tambahkan entri di sini setiap kali
// ada perintah/fitur baru supaya menu tidak ketinggalan.
func buildAdminMenuText() string {
	fm := config.GetFeatureManager()

	var sb strings.Builder
	sb.WriteString("<b>🧭 MENU ADMIN KOMETIKA LITE</b>\n")
	sb.WriteString("<i>Daftar semua fitur yang terdaftar di bot.</i>\n\n")

	sb.WriteString("<b>📥 Downloader Media</b>\n")
	sb.WriteString("• Platform: TikTok, Instagram, Facebook, Twitter/X, Terabox, MediaFire\n")
	sb.WriteString("• DM: cukup kirim link\n")
	sb.WriteString("• Grup: <code>/dl &lt;link&gt;</code> atau mention bot\n")
	sb.WriteString("• Prefix perintah: <code>/</code> <code>.</code> <code>!</code>\n\n")

	sb.WriteString("<b>⌨️ Perintah Umum</b>\n")
	sb.WriteString("• <code>/start</code> - Mulai bot\n")
	sb.WriteString("• <code>/help</code> - Panduan penggunaan\n")
	sb.WriteString("• <code>/ping</code> - Cek respons bot\n")
	sb.WriteString("• <code>/fiture</code> / <code>/status</code> - Status toggle fitur\n")
	sb.WriteString("• <code>/goroutine</code> - Status runtime Go (DM only)\n")
	sb.WriteString("• <code>/speedtest</code> - Uji kecepatan jaringan server\n\n")

	sb.WriteString("<b>🔐 Perintah Owner / Admin</b>\n")
	sb.WriteString("• <code>/menu</code> - Menu ini\n")
	sb.WriteString("• <code>/uptime</code> - Info server &amp; sistem\n")
	sb.WriteString("• <code>/getid</code> - ID user / grup / channel\n")
	sb.WriteString("• <code>/getlog</code> - Unduh log server (DM owner)\n")
	sb.WriteString("• <code>/on &lt;fitur&gt;</code> - Aktifkan fitur\n")
	sb.WriteString("• <code>/off &lt;fitur&gt;</code> - Nonaktifkan fitur\n")
	sb.WriteString("• <code>/guestmode on|off|toggle|status</code> - Kelola Guest Mode\n\n")

	sb.WriteString("<b>🧩 Guest Mode (inline di chat)</b>\n")
	sb.WriteString("• Platform: TikTok, Instagram, Facebook, Twitter/X\n")
	sb.WriteString("• Album belum didukung\n")
	sb.WriteString("• Butuh <code>GROUP_ID</code>/<code>GROUP_HASH</code> sebagai gudang media\n\n")

	sb.WriteString("<b>🖱 Tombol Callback</b>\n")
	sb.WriteString("• 🎵 Unduh Audio (MP3) - dari video TikTok/Instagram/Facebook\n")
	sb.WriteString("• 📂 Navigasi file Terabox\n\n")

	sb.WriteString("<b>📊 Status Fitur</b>\n")
	for _, feature := range validFeatures {
		icon := "❌ Nonaktif"
		if fm.IsEnabled(feature) {
			icon = "✅ Aktif"
		}
		name := featureDisplayName[feature]
		if name == "" {
			name = capitalize(feature)
		}
		fmt.Fprintf(&sb, "• %-12s %s\n", name, icon)
	}

	sb.WriteString("\n<b>Alias /on &amp; /off:</b> <code>")
	sb.WriteString(featureAlias)
	sb.WriteString("</code>\n")

	sb.WriteString("\n🔒 <i>Menu ini hanya untuk Owner / Root Admin.</i>")

	return sb.String()
}
