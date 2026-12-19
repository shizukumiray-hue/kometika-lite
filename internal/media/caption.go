package media

import (
	"strings"

	"github.com/gotd/td/tg"

	"kometika-lite/internal/config"
)

const (
	// BotURL adalah tautan resmi bot yang ditampilkan pada caption.
	BotURL = "https://t.me/Kometika_bot"
	// botCaptionText adalah teks yang dijadikan tautan di caption.
	botCaptionText = "Kometika"
	// maxCaptionUTF16 adalah batas caption media dari server Telegram
	// (dihitung dalam code unit UTF-16, bukan byte/rune).
	maxCaptionUTF16 = 1024
)

// Caption adalah caption media beserta entities formatting-nya.
//
// Telegram membatasi panjang caption media 1024 code unit UTF-16, sedangkan
// entities (blockquote, tautan, bold) memakai offset dalam satuan yang sama.
type Caption struct {
	Text     string
	Entities []tg.MessageEntityClass
}

// PlainCaption membuat caption tanpa formatting.
func PlainCaption(text string) Caption {
	return Caption{Text: text}
}

// MediaCaption membangun caption media (video/foto): judul sebagai kutipan
// (blockquote) dan "Kometika" sebagai tautan ke BotURL.
//
// Judul dipotong otomatis agar total caption (judul + suffix) tidak melewati
// batas 1024 code unit UTF-16 milik server Telegram.
func MediaCaption(title string) Caption {
	suffix := "\n\n" + botCaptionText
	title = strings.TrimSpace(title)
	title = config.TruncateUTF16(title, maxCaptionUTF16-config.UTF16Len(suffix))

	link := &tg.MessageEntityTextURL{
		Offset: 0,
		Length: config.UTF16Len(botCaptionText),
		URL:    BotURL,
	}

	if title == "" {
		return Caption{
			Text:     botCaptionText,
			Entities: []tg.MessageEntityClass{link},
		}
	}

	titleLen := config.UTF16Len(title)
	link.Offset = titleLen + 2 // setelah judul + "\n\n"

	return Caption{
		Text: title + suffix,
		Entities: []tg.MessageEntityClass{
			&tg.MessageEntityBlockquote{Offset: 0, Length: titleLen},
			link,
		},
	}
}
