package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram/message"
	htmlparser "github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"

	"kometika-lite/internal/api"
	"kometika-lite/internal/api/facebook"
	"kometika-lite/internal/api/instagram"
	"kometika-lite/internal/api/tiktok"
	"kometika-lite/internal/api/twiter"
	"kometika-lite/internal/assets"
	"kometika-lite/internal/config"
	"kometika-lite/internal/log"
	"kometika-lite/internal/media"
)

const (
	maxGuestVideoSize = 60 * 1024 * 1024 // 60 MB
	maxGuestImageSize = 20 * 1024 * 1024 // 20 MB

	// maxGuestFloodWait membatasi FLOOD_WAIT yang boleh ditunggu di dalam guest query.
	// Query guest punya masa berlaku, jadi menunggu flood wait terlalu lama
	// hanya membuat jawaban kedaluwarsa.
	maxGuestFloodWait = 60 * time.Second
)

var (
	// cachePeer adalah peer tujuan upload media guest mode (grup/channel cache).
	// Satu peer cukup untuk semua chat: file ID Telegram bersifat global per bot,
	// jadi media yang diunggah ke cache bisa dirujuk dari chat mana pun.
	cachePeer   tg.InputPeerClass
	cachePeerMu sync.RWMutex
)

// InitGuestMode menyetel peer cache untuk upload media guest mode.
// Cukup dipanggil sekali dengan grup/channel cache dari GROUP_ID.
func InitGuestMode(peer tg.InputPeerClass) {
	cachePeerMu.Lock()
	defer cachePeerMu.Unlock()
	cachePeer = peer
}

func getCachePeer() tg.InputPeerClass {
	cachePeerMu.RLock()
	defer cachePeerMu.RUnlock()
	return cachePeer
}

// HandleGuestModeCommand menangani /guestmode atau /guest [on|off|status|toggle]
func HandleGuestModeCommand(ctx context.Context, client *tg.Client, msg *tg.Message, entities tg.Entities, args []string, user *tg.User, rootID int64, logger *zap.Logger) error {
	peer, _ := GetPeerFromMessage(ctx, client, msg, entities)
	if peer == nil {
		return nil
	}
	msgSender := message.NewSender(client).To(peer).Reply(msg.ID)

	if user == nil || user.ID != rootID {
		updates, _ := msgSender.StyledText(ctx, htmlparser.String(nil, "❌ <b>Akses Ditolak.</b>\nHanya Owner yang diizinkan mengelola Guest Mode."))
		scheduleDeleteUpdates(client, peer, updates)
		return nil
	}

	fm := config.GetFeatureManager()
	subCmd := ""
	if len(args) > 0 {
		subCmd = strings.ToLower(strings.TrimSpace(args[0]))
	}

	switch subCmd {
	case "on", "enable", "1":
		fm.Enable("guest_mode")
		logger.Info("Guest mode diaktifkan oleh owner", zap.Int64("user_id", user.ID))
		_, _ = msgSender.StyledText(ctx, htmlparser.String(nil, "✅ <b>Guest Mode</b> telah <u>diaktifkan</u>."))
	case "off", "disable", "0":
		fm.Disable("guest_mode")
		logger.Info("Guest mode dinonaktifkan oleh owner", zap.Int64("user_id", user.ID))
		_, _ = msgSender.StyledText(ctx, htmlparser.String(nil, "❌ <b>Guest Mode</b> telah <u>dinonaktifkan</u>."))
	case "toggle":
		current := fm.IsEnabled("guest_mode")
		if current {
			fm.Disable("guest_mode")
			logger.Info("Guest mode ditoggle off oleh owner", zap.Int64("user_id", user.ID))
			_, _ = msgSender.StyledText(ctx, htmlparser.String(nil, "❌ <b>Guest Mode</b> telah <u>dinonaktifkan</u>."))
		} else {
			fm.Enable("guest_mode")
			logger.Info("Guest mode ditoggle on oleh owner", zap.Int64("user_id", user.ID))
			_, _ = msgSender.StyledText(ctx, htmlparser.String(nil, "✅ <b>Guest Mode</b> telah <u>diaktifkan</u>."))
		}
	case "status", "":
		statusText := "❌ <b>Nonaktif</b>"
		if fm.IsEnabled("guest_mode") {
			statusText = "✅ <b>Aktif</b>"
		}
		text := fmt.Sprintf("🛡️ <b>Status Guest Mode:</b> %s\n\n<b>Penggunaan:</b>\n• <code>/guestmode on</code> - Mengaktifkan fitur\n• <code>/guestmode off</code> - Menonaktifkan fitur\n• <code>/guestmode toggle</code> - Toggle status fitur\n• <code>/guestmode status</code> - Cek status fitur", statusText)
		_, _ = msgSender.StyledText(ctx, htmlparser.String(nil, text))
	default:
		updates, _ := msgSender.StyledText(ctx, htmlparser.String(nil, "⚠️ <b>Sub-command tidak dikenal.</b>\nGunakan: <code>/guestmode [on|off|toggle|status]</code>"))
		scheduleDeleteUpdates(client, peer, updates)
	}

	return nil
}

// HandleBotGuestChatQuery menangani query Telegram UpdateBotGuestChatQuery.
// Dipanggil ketika user mention @botusername di chat (private/grup/supergroup),
// dengan atau tanpa reply ke pesan yang berisi URL.
func HandleBotGuestChatQuery(ctx context.Context, client *tg.Client, upd *tg.UpdateBotGuestChatQuery, logger *zap.Logger) error {
	msg, ok := upd.Message.(*tg.Message)
	if !ok {
		return nil
	}

	// Trigger boleh tanpa teks asalkan ada reference message (pesan yang
	// di-reply) yang bisa dibaca, mis. user reply URL dengan sticker.
	if msg.Message == "" && len(upd.ReferenceMessages) == 0 {
		return nil
	}

	text := msg.Message

	// Ambil user ID yang memanggil bot
	var userID int64
	if msg.FromID != nil {
		if peer, ok := msg.FromID.(*tg.PeerUser); ok {
			userID = peer.UserID
		}
	}
	if userID == 0 && msg.PeerID != nil {
		if peer, ok := msg.PeerID.(*tg.PeerUser); ok {
			userID = peer.UserID
		}
	}

	// Ambil chat ID untuk cache peer lookup
	var chatID int64
	if msg.PeerID != nil {
		switch p := msg.PeerID.(type) {
		case *tg.PeerUser:
			chatID = p.UserID
		case *tg.PeerChat:
			chatID = p.ChatID
		case *tg.PeerChannel:
			chatID = p.ChannelID
		}
	}

	queryID := upd.QueryID

	// Ekstraksi URL dari pesan trigger (@username)
	url := config.FirstSupportedURL(text, msg.Entities)

	// Jika tidak ada URL di pesan trigger, cek reference_messages (pesan yang di-reply)
	if url == "" && len(upd.ReferenceMessages) > 0 {
		for _, refMsg := range upd.ReferenceMessages {
			if refMsgClass, ok := refMsg.(*tg.Message); ok && refMsgClass.Message != "" {
				url = config.FirstSupportedURL(refMsgClass.Message, refMsgClass.Entities)
				if url != "" {
					logger.Info("URL ditemukan dari reference message (reply)", zap.String("url", url))
					break
				}
			}
		}
	}

	if url == "" {
		return nil
	}

	fm := config.GetFeatureManager()
	if !fm.IsEnabled("guest_mode") {
		logger.Info("Guest query ditolak: guest_mode dinonaktifkan", zap.Int64("user_id", userID))
		_, err := sendGuestInlineResult(ctx, client, queryID, "❌ Guest Mode saat ini sedang dinonaktifkan oleh admin.")
		return err
	}

	logger.Info("Guest query", zap.String("url", url), zap.Int64("user_id", userID), zap.Int64("chat_id", chatID))
	log.LogInfo(ctx, "📩 Guest query: "+url)

	inlineMsgID, err := sendGuestInlineResult(ctx, client, queryID, "⏳ Memproses URL, mohon tunggu...")
	if err != nil {
		logger.Error("Gagal kirim inline result", zap.Error(err))
		log.LogError(ctx, "GuestSendInline", err, "query_id="+fmt.Sprintf("%d", queryID))
		return err
	}

	// Buat context yang dapat dibatalkan untuk graceful shutdown
	guestCtx, cancel := context.WithCancel(ctx)
	safeGoCtx("guest-task", guestCtx, func(gCtx context.Context) {
		processGuestTask(gCtx, client, inlineMsgID, url, chatID, logger)
		cancel()
	})
	return nil
}

func sendGuestInlineResult(ctx context.Context, client *tg.Client, queryID int64, text string) (tg.InputBotInlineMessageIDClass, error) {
	resultID := fmt.Sprintf("guest_%d", time.Now().UnixNano())
	result := &tg.InputBotInlineResult{
		ID:    resultID,
		Type:  "article",
		Title: text,
		SendMessage: &tg.InputBotInlineMessageText{
			Message: text,
		},
	}
	req := &tg.MessagesSetBotGuestChatResultRequest{
		QueryID: queryID,
		Result:  result,
	}
	return client.MessagesSetBotGuestChatResult(ctx, req)
}

func processGuestTask(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, url string, chatID int64, logger *zap.Logger) {
	var err error
	fm := config.GetFeatureManager()

	switch {
	case config.IsPlatformURL(url, "tiktok"):
		if !fm.IsEnabled("tiktok") {
			editGuestInlineText(ctx, client, inlineMsgID, "❌ Fitur TikTok sedang dinonaktifkan.")
			return
		}
		err = processGuestTikTok(ctx, client, inlineMsgID, url, chatID, logger)

	case config.IsPlatformURL(url, "instagram"):
		if !fm.IsEnabled("instagram") {
			editGuestInlineText(ctx, client, inlineMsgID, "❌ Fitur Instagram sedang dinonaktifkan.")
			return
		}
		err = processGuestInstagram(ctx, client, inlineMsgID, url, chatID, logger)

	case config.IsPlatformURL(url, "facebook"):
		if !fm.IsEnabled("facebook") {
			editGuestInlineText(ctx, client, inlineMsgID, "❌ Fitur Facebook sedang dinonaktifkan.")
			return
		}
		err = processGuestFacebook(ctx, client, inlineMsgID, url, chatID, logger)

	case config.IsPlatformURL(url, "twitter"):
		if !fm.IsEnabled("twitter") {
			editGuestInlineText(ctx, client, inlineMsgID, "❌ Fitur Twitter (X) sedang dinonaktifkan.")
			return
		}
		err = processGuestTwitter(ctx, client, inlineMsgID, url, chatID, logger)

	default:
		editGuestInlineText(ctx, client, inlineMsgID, "⚠️ Platform tidak didukung.\n\nGuest Mode saat ini hanya mendukung TikTok, Instagram, Facebook, dan Twitter (X).")
		log.LogWarn(ctx, "GuestUnsupported", "Platform tidak didukung", "url="+url)
		return
	}

	if err != nil {
		logger.Error("Guest process error", zap.Error(err), zap.String("url", url))
		log.LogError(ctx, "GuestProcess", err, "url="+url)
		editGuestInlineText(ctx, client, inlineMsgID, fmt.Sprintf("❌ Gagal memproses media: %v", err))
	}
}

// --- Platform Handlers ---

func processGuestTikTok(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, url string, chatID int64, logger *zap.Logger) error {
	editGuestInlineText(ctx, client, inlineMsgID, "🔍 Mendeteksi TikTok...")
	data, stream, err := tiktok.FetchTikTokDataWithFallback(ctx, logger, url, nil)
	if err != nil {
		return err
	}
	if stream != nil {
		defer func() { _ = stream.Close() }()
	}
	if data.VideoURL == "" {
		return fmt.Errorf("tidak ada video URL")
	}
	if data.IsAlbum && len(data.ImageURLs) > 1 {
		editGuestInlineText(ctx, client, inlineMsgID, "❌ Album tidak didukung di Guest Mode.")
		return nil
	}

	editGuestInlineText(ctx, client, inlineMsgID, "📥 Mengunduh video...")
	info := api.ContentTypeInfo{
		MimeType:  "video/mp4",
		Category:  api.ContentVideo,
		Extension: ".mp4",
	}
	filename := fmt.Sprintf("%s.mp4", data.ID)
	fileID, accessHash, fileRef, err := uploadMediaToCacheWithRetry(ctx, client, chatID, data.VideoURL, info, filename, data.CoverURL, 3)
	if err != nil {
		return err
	}
	caption := media.MediaCaption(data.Title)
	inputMedia := &tg.InputMediaDocument{
		ID: &tg.InputDocument{
			ID:            fileID,
			AccessHash:    accessHash,
			FileReference: fileRef,
		},
	}
	return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
}

func processGuestInstagram(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, url string, chatID int64, logger *zap.Logger) error {
	editGuestInlineText(ctx, client, inlineMsgID, "🔍 Mendeteksi Instagram...")
	data, err := instagram.FetchInstagramDataWithFallback(ctx, url)
	if err != nil {
		return err
	}
	if len(data.ImageURLs) > 1 {
		editGuestInlineText(ctx, client, inlineMsgID, "❌ Album tidak didukung di Guest Mode.")
		return nil
	}
	if data.VideoURL != "" {
		editGuestInlineText(ctx, client, inlineMsgID, "📥 Mengunduh video...")
		info := api.ContentTypeInfo{
			MimeType:  "video/mp4",
			Category:  api.ContentVideo,
			Extension: ".mp4",
		}
		filename := fmt.Sprintf("%s.mp4", data.ID)
		fileID, accessHash, fileRef, err := uploadMediaToCacheWithRetry(ctx, client, chatID, data.VideoURL, info, filename, data.CoverURL, 3)
		if err != nil {
			return err
		}
		caption := media.MediaCaption(data.Title)
		inputMedia := &tg.InputMediaDocument{
			ID: &tg.InputDocument{
				ID:            fileID,
				AccessHash:    accessHash,
				FileReference: fileRef,
			},
		}
		return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
	}
	if len(data.ImageURLs) == 1 {
		imgURL := data.ImageURLs[0]
		editGuestInlineText(ctx, client, inlineMsgID, "📥 Mengunduh foto...")
		fileID, accessHash, fileRef, err := uploadImageToCacheWithRetry(ctx, client, chatID, imgURL, 3)
		if err != nil {
			return err
		}
		caption := media.MediaCaption(data.Title)
		inputMedia := &tg.InputMediaPhoto{
			ID: &tg.InputPhoto{
				ID:            fileID,
				AccessHash:    accessHash,
				FileReference: fileRef,
			},
		}
		return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
	}
	return fmt.Errorf("tidak ada media")
}

func processGuestFacebook(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, url string, chatID int64, logger *zap.Logger) error {
	editGuestInlineText(ctx, client, inlineMsgID, "🔍 Mendeteksi Facebook...")
	data, err := facebook.FetchFacebookWithFallback(ctx, logger, url)
	if err != nil {
		return err
	}
	if data.VidioURL == "" {
		return fmt.Errorf("tidak ada video URL")
	}
	editGuestInlineText(ctx, client, inlineMsgID, "📥 Mengunduh video...")
	info := api.ContentTypeInfo{
		MimeType:  "video/mp4",
		Category:  api.ContentVideo,
		Extension: ".mp4",
	}
	filename := fmt.Sprintf("%s.mp4", data.ID)
	fileID, accessHash, fileRef, err := uploadMediaToCacheWithRetry(ctx, client, chatID, data.VidioURL, info, filename, data.CoverURL, 3)
	if err != nil {
		return err
	}
	caption := media.MediaCaption(data.Title)
	inputMedia := &tg.InputMediaDocument{
		ID: &tg.InputDocument{
			ID:            fileID,
			AccessHash:    accessHash,
			FileReference: fileRef,
		},
	}
	return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
}

func processGuestTwitter(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, url string, chatID int64, logger *zap.Logger) error {
	editGuestInlineText(ctx, client, inlineMsgID, "🔍 Mendeteksi Twitter...")
	data, err := twiter.FetchTwitterWithFallback(ctx, url)
	if err != nil {
		return err
	}
	if data.DownloadURL == "" {
		return fmt.Errorf("tidak ada media URL")
	}
	if data.IsAlbum && len(data.ImageURLs) > 1 {
		editGuestInlineText(ctx, client, inlineMsgID, "❌ Album tidak didukung di Guest Mode.")
		return nil
	}
	editGuestInlineText(ctx, client, inlineMsgID, "📥 Mengunduh media...")
	info := api.ContentTypeInfo{
		MimeType:  "video/mp4",
		Category:  api.ContentVideo,
		Extension: ".mp4",
	}
	filename := fmt.Sprintf("%s.mp4", data.ID)
	fileID, accessHash, fileRef, err := uploadMediaToCacheWithRetry(ctx, client, chatID, data.DownloadURL, info, filename, data.CoverURL, 3)
	if err != nil {
		fileID, accessHash, fileRef, err2 := uploadImageToCacheWithRetry(ctx, client, chatID, data.DownloadURL, 3)
		if err2 != nil {
			return err
		}
		caption := media.MediaCaption(data.Title)
		inputMedia := &tg.InputMediaPhoto{
			ID: &tg.InputPhoto{
				ID:            fileID,
				AccessHash:    accessHash,
				FileReference: fileRef,
			},
		}
		return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
	}
	caption := media.MediaCaption(data.Title)
	inputMedia := &tg.InputMediaDocument{
		ID: &tg.InputDocument{
			ID:            fileID,
			AccessHash:    accessHash,
			FileReference: fileRef,
		},
	}
	return editGuestInlineMedia(ctx, client, inlineMsgID, inputMedia, caption)
}

// --- Upload Helper Functions ---

func uploadMediaToCacheWithRetry(ctx context.Context, client *tg.Client, chatID int64, mediaURL string, info api.ContentTypeInfo, filename, thumbURL string, maxRetries int) (int64, int64, []byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		fileID, accessHash, fileRef, err := uploadMediaToCache(ctx, client, chatID, mediaURL, info, filename, thumbURL)
		if err == nil {
			return fileID, accessHash, fileRef, nil
		}
		lastErr = err

		delay, retryable := uploadRetryDelay(err, attempt)
		if !retryable {
			return 0, 0, nil, err
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, 0, nil, ctx.Err()
		}
	}
	return 0, 0, nil, fmt.Errorf("setelah %d percobaan: %w", maxRetries, lastErr)
}

func uploadImageToCacheWithRetry(ctx context.Context, client *tg.Client, chatID int64, imageURL string, maxRetries int) (int64, int64, []byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		fileID, accessHash, fileRef, err := uploadImageToCache(ctx, client, chatID, imageURL)
		if err == nil {
			return fileID, accessHash, fileRef, nil
		}
		lastErr = err

		delay, retryable := uploadRetryDelay(err, attempt)
		if !retryable {
			return 0, 0, nil, err
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, 0, nil, ctx.Err()
		}
	}
	return 0, 0, nil, fmt.Errorf("setelah %d percobaan: %w", maxRetries, lastErr)
}

// uploadRetryDelay menentukan jeda sebelum percobaan ulang.
// retryable=false berarti error permanen: mengulang request yang sama tidak
// akan mengubah hasil (mis. USER_IS_BOT, PEER_ID_INVALID, CHAT_WRITE_FORBIDDEN).
func uploadRetryDelay(err error, attempt int) (time.Duration, bool) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, false
	}
	if d, ok := tgerr.AsFloodWait(err); ok {
		if d > maxGuestFloodWait {
			return 0, false
		}
		return d + time.Second, true
	}
	if rpcErr, ok := tgerr.As(err); ok {
		// Error 4xx (selain FLOOD_WAIT 420) menandakan masalah permanen
		// pada request, bukan gangguan sementara.
		if rpcErr.Code >= 400 && rpcErr.Code < 500 && rpcErr.Code != 420 {
			return 0, false
		}
	}
	return time.Duration(attempt) * 500 * time.Millisecond, true
}

func uploadMediaToCache(ctx context.Context, client *tg.Client, chatID int64, mediaURL string, info api.ContentTypeInfo, filename, thumbURL string) (int64, int64, []byte, error) {
	stream, _, err := api.GetVideoStream(ctx, mediaURL)
	if err != nil {
		return 0, 0, nil, err
	}
	defer func() { _ = stream.Close() }()

	limitedStream := io.LimitReader(stream, maxGuestVideoSize)

	peer := getCachePeer()
	if peer == nil {
		// Bot tidak bisa memakai Saved Messages miliknya sendiri:
		// mengirim media ke peer bot menghasilkan USER_IS_BOT.
		return 0, 0, nil, fmt.Errorf("cache peer belum diset: isi GROUP_ID/GROUP_HASH dengan grup/channel tempat bot bisa mengirim pesan")
	}

	up := uploader.NewUploader(client).WithThreads(1)
	file, err := up.FromReader(ctx, filename, limitedStream)
	if err != nil {
		return 0, 0, nil, err
	}

	var thumbFile tg.InputFileClass
	if thumbURL != "" {
		thumbBytes, err := api.GetThumbnailWithProxyFallback(ctx, thumbURL)
		switch {
		case err != nil:
			zap.L().Warn("Gagal ambil thumbnail video",
				zap.String("url", thumbURL),
				zap.Error(err),
			)
		case len(thumbBytes) == 0:
			zap.L().Debug("Thumbnail video kosong", zap.String("url", thumbURL))
		default:
			// Cover CDN bisa WebP/PNG atau beresolusi besar; Telegram
			// hanya menerima thumbnail JPEG berukuran kecil.
			safeThumb, convErr := media.ProcessThumbnailBytes(bytes.NewReader(thumbBytes))
			if convErr != nil {
				zap.L().Warn("Thumbnail video tidak valid, dilewati",
					zap.String("url", thumbURL),
					zap.Error(convErr),
				)
				break
			}
			var upErr error
			thumbFile, upErr = up.FromBytes(ctx, "thumb.jpg", safeThumb)
			if upErr != nil {
				zap.L().Warn("Gagal upload thumbnail video", zap.Error(upErr))
			}
		}
	}
	if thumbFile == nil && info.Category == api.ContentVideo {
		// Fallback thumbnail bawaan supaya video tetap punya preview.
		if t, thumbErr := up.FromBytes(ctx, "thumb.jpg", assets.DefaultThumbnail); thumbErr == nil {
			thumbFile = t
		}
	}

	doc := &tg.InputMediaUploadedDocument{
		File:     file,
		MimeType: info.MimeType,
	}
	if thumbFile != nil {
		doc.SetThumb(thumbFile)
	}

	var attrs []tg.DocumentAttributeClass
	switch info.Category {
	case api.ContentVideo:
		videoAttr := &tg.DocumentAttributeVideo{}
		if info.MimeType == "video/mp4" {
			videoAttr.SupportsStreaming = true
		}
		attrs = append(attrs, videoAttr)
	case api.ContentAudio:
		attrs = append(attrs, &tg.DocumentAttributeAudio{})
	}
	attrs = append(attrs, &tg.DocumentAttributeFilename{FileName: filename})
	doc.Attributes = attrs

	randID, err := media.RandomID()
	if err != nil {
		return 0, 0, nil, err
	}

	req := &tg.MessagesSendMediaRequest{
		Peer:     peer,
		Media:    doc,
		Message:  "temp",
		RandomID: randID,
	}
	updates, err := client.MessagesSendMedia(ctx, req)
	if err != nil {
		return 0, 0, nil, err
	}

	switch v := updates.(type) {
	case *tg.Updates:
		for _, update := range v.Updates {
			if msg, ok := update.(*tg.UpdateNewMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if docMedia, ok := m.Media.(*tg.MessageMediaDocument); ok {
						if doc, ok := docMedia.Document.(*tg.Document); ok {
							return doc.ID, doc.AccessHash, doc.FileReference, nil
						}
					}
				}
			}
			if msg, ok := update.(*tg.UpdateNewChannelMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if docMedia, ok := m.Media.(*tg.MessageMediaDocument); ok {
						if doc, ok := docMedia.Document.(*tg.Document); ok {
							return doc.ID, doc.AccessHash, doc.FileReference, nil
						}
					}
				}
			}
		}
	case *tg.UpdatesCombined:
		for _, update := range v.Updates {
			if msg, ok := update.(*tg.UpdateNewMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if docMedia, ok := m.Media.(*tg.MessageMediaDocument); ok {
						if doc, ok := docMedia.Document.(*tg.Document); ok {
							return doc.ID, doc.AccessHash, doc.FileReference, nil
						}
					}
				}
			}
			if msg, ok := update.(*tg.UpdateNewChannelMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if docMedia, ok := m.Media.(*tg.MessageMediaDocument); ok {
						if doc, ok := docMedia.Document.(*tg.Document); ok {
							return doc.ID, doc.AccessHash, doc.FileReference, nil
						}
					}
				}
			}
		}
	case *tg.UpdateShortSentMessage:
		if docMedia, ok := v.Media.(*tg.MessageMediaDocument); ok {
			if doc, ok := docMedia.Document.(*tg.Document); ok {
				return doc.ID, doc.AccessHash, doc.FileReference, nil
			}
		}
	default:
		return 0, 0, nil, fmt.Errorf("tipe updates tidak didukung: %T", updates)
	}
	return 0, 0, nil, fmt.Errorf("tidak dapat menemukan document ID")
}

func uploadImageToCache(ctx context.Context, client *tg.Client, chatID int64, imageURL string) (int64, int64, []byte, error) {
	stream, _, err := api.GetVideoStream(ctx, imageURL)
	if err != nil {
		return 0, 0, nil, err
	}
	defer func() { _ = stream.Close() }()

	limitedStream := io.LimitReader(stream, maxGuestImageSize)
	body, err := io.ReadAll(limitedStream)
	if err != nil {
		return 0, 0, nil, err
	}

	convertedBody, err := media.ProcessAndValidateImageBytes(bytes.NewReader(body), nil)
	if err == nil && len(convertedBody) > 0 {
		body = convertedBody
	}

	peer := getCachePeer()
	if peer == nil {
		// Sama seperti upload video: peer bot (Saved Messages) ditolak
		// server dengan USER_IS_BOT.
		return 0, 0, nil, fmt.Errorf("cache peer belum diset: isi GROUP_ID/GROUP_HASH dengan grup/channel tempat bot bisa mengirim pesan")
	}

	up := uploader.NewUploader(client).WithThreads(1)
	file, err := up.FromBytes(ctx, "temp.jpg", body)
	if err != nil {
		return 0, 0, nil, err
	}

	randID, err := media.RandomID()
	if err != nil {
		return 0, 0, nil, err
	}

	req := &tg.MessagesSendMediaRequest{
		Peer:     peer,
		Media:    &tg.InputMediaUploadedPhoto{File: file},
		Message:  "temp",
		RandomID: randID,
	}
	updates, err := client.MessagesSendMedia(ctx, req)
	if err != nil {
		return 0, 0, nil, err
	}

	switch v := updates.(type) {
	case *tg.Updates:
		for _, update := range v.Updates {
			if msg, ok := update.(*tg.UpdateNewMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if photoMedia, ok := m.Media.(*tg.MessageMediaPhoto); ok {
						if photo, ok := photoMedia.Photo.(*tg.Photo); ok {
							return photo.ID, photo.AccessHash, photo.FileReference, nil
						}
					}
				}
			}
			if msg, ok := update.(*tg.UpdateNewChannelMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if photoMedia, ok := m.Media.(*tg.MessageMediaPhoto); ok {
						if photo, ok := photoMedia.Photo.(*tg.Photo); ok {
							return photo.ID, photo.AccessHash, photo.FileReference, nil
						}
					}
				}
			}
		}
	case *tg.UpdatesCombined:
		for _, update := range v.Updates {
			if msg, ok := update.(*tg.UpdateNewMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if photoMedia, ok := m.Media.(*tg.MessageMediaPhoto); ok {
						if photo, ok := photoMedia.Photo.(*tg.Photo); ok {
							return photo.ID, photo.AccessHash, photo.FileReference, nil
						}
					}
				}
			}
			if msg, ok := update.(*tg.UpdateNewChannelMessage); ok {
				if m, ok := msg.Message.(*tg.Message); ok {
					if photoMedia, ok := m.Media.(*tg.MessageMediaPhoto); ok {
						if photo, ok := photoMedia.Photo.(*tg.Photo); ok {
							return photo.ID, photo.AccessHash, photo.FileReference, nil
						}
					}
				}
			}
		}
	case *tg.UpdateShortSentMessage:
		if photoMedia, ok := v.Media.(*tg.MessageMediaPhoto); ok {
			if photo, ok := photoMedia.Photo.(*tg.Photo); ok {
				return photo.ID, photo.AccessHash, photo.FileReference, nil
			}
		}
	default:
		return 0, 0, nil, fmt.Errorf("tipe updates tidak didukung: %T", updates)
	}
	return 0, 0, nil, fmt.Errorf("tidak dapat menemukan photo ID")
}

func editGuestInlineText(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, text string) {
	editGuestInlineTextRaw(ctx, client, inlineMsgID, text)
	// Pesan error/peringatan tidak dibiarkan menumpuk di chat.
	if isTransientNotice(text) {
		scheduleGuestCleanup(client, inlineMsgID, text)
	}
}

// editGuestInlineTextRaw mengedit pesan guest inline tanpa menjadwalkan
// pembersihan (dipakai juga oleh scheduleGuestCleanup saat fallback).
func editGuestInlineTextRaw(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, text string) {
	req := &tg.MessagesEditInlineBotMessageRequest{
		ID: inlineMsgID,
	}
	req.Message = text
	if _, err := client.MessagesEditInlineBotMessage(ctx, req); err != nil {
		zap.L().Warn("Gagal edit pesan guest inline",
			zap.Error(err),
			zap.String("text", text),
		)
	}
}

func editGuestInlineMedia(ctx context.Context, client *tg.Client, inlineMsgID tg.InputBotInlineMessageIDClass, inputMedia tg.InputMediaClass, caption media.Caption) error {
	req := &tg.MessagesEditInlineBotMessageRequest{
		ID:    inlineMsgID,
		Media: inputMedia,
	}
	if caption.Text != "" {
		req.Message = caption.Text
		if len(caption.Entities) > 0 {
			req.SetEntities(caption.Entities)
		}
	}
	_, err := client.MessagesEditInlineBotMessage(ctx, req)
	return err
}
