package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message/markup"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"

	"kometika-lite/internal/api"
	"kometika-lite/internal/api/tiktok"
	"kometika-lite/internal/cache"
	"kometika-lite/internal/config"
	"kometika-lite/internal/log"
	"kometika-lite/internal/media"
)

func HandleTikTok(ctx context.Context, client *tg.Client, msg *tg.Message, entities tg.Entities, url string, logger *zap.Logger) error {
	if !strings.Contains(url, "tiktok.com") && !strings.Contains(url, "vm.tiktok.com") {
		return nil
	}

	// Cek feature toggle
	fm := config.GetFeatureManager()
	if !fm.IsEnabled("tiktok") {
		logger.Info("Fitur TikTok dinonaktifkan")
		return nil
	}

	// Gunakan middleware WithLoading
	return WithLoading(ctx, client, msg, entities, "TikTok", logger, func(ctx context.Context, lc *LoadingContext) error {
		return processTikTok(ctx, client, lc, url, logger)
	})
}

func processTikTok(ctx context.Context, client *tg.Client, lc *LoadingContext, url string, logger *zap.Logger) error {
	mediaSender := media.NewMediaSender(client)

	data, stream, err := tiktok.FetchTikTokDataWithFallback(ctx, logger, url, func(apiName string, failErr error) {
		logger.Warn("API Gagal (Otomatis Skip)", zap.String("api", apiName), zap.Error(failErr))
		log.LogWarn(ctx, "TikTokAPI_"+apiName, failErr.Error(), "url="+url)
	})

	if err != nil {
		logger.Warn("Semua API gagal", zap.Error(err))
		log.LogError(ctx, "TikTok.FetchData", err, "url="+url)

		// Edit pesan loading menjadi error
		if lc.ProgressMsgID != 0 {
			_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "❌ Gagal mengambil data dari TikTok.", logger)
		}
		return nil
	}

	if stream != nil {
		defer func() { _ = stream.Close() }()
	}

	title := data.Title
	if len(title) > 1000 {
		title = title[:1000] + "..."
	}

	// Album handler
	if data.IsAlbum && len(data.ImageURLs) > 0 {
		if lc.ProgressMsgID != 0 {
			_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "📥 Mengunduh album...", logger)
		}

		err = kirimAlbumStream(ctx, client, lc.Peer, title, data.ImageURLs, lc.ReplyTo, logger)
		if err != nil {
			logger.Error("Gagal kirim album", zap.Error(err))
			log.LogError(ctx, "TikTok.SendAlbum", err, "url="+url)
			if lc.ProgressMsgID != 0 {
				_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "❌ Gagal mengirim foto.", logger)
			}
		}
		return nil
	}

	if data.VideoURL == "" {
		if lc.ProgressMsgID != 0 {
			_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "❌ Tidak ditemukan URL video.", logger)
		}
		return nil
	}

	// Simpan audio ke cache
	if data.AudioURL != "" && data.ID != "" {
		cache.SetAudio(data.ID, data.AudioURL, data.Title, "Tiktok Music")
		logger.Info("Audio disimpan ke cache", zap.String("video_id", data.ID))
	}

	// Update pesan loading
	if lc.ProgressMsgID != 0 {
		_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "📥 Mengunduh video...", logger)
	}

	// Deteksi tipe konten otomatis
	info, fullStream, err := api.DetectAndClassifyStream(stream)
	if err != nil {
		logger.Warn("Gagal deteksi tipe konten, fallback ke video/mp4", zap.Error(err))
		info = api.ContentTypeInfo{
			MimeType:  "video/mp4",
			Category:  api.ContentVideo,
			Extension: ".mp4",
		}
		fullStream = stream
	}

	// Persiapan thumbnail (dinormalisasi ke JPEG kecil oleh MediaSender)
	thumbFile := mediaSender.PrepareThumbnail(ctx, data.CoverURL)
	if thumbFile == nil && data.CoverURL != "" {
		logger.Warn("Gagal siapkan thumbnail, video memakai thumbnail default")
	}

	var replyMarkup tg.ReplyMarkupClass
	if data.AudioURL != "" && data.ID != "" {
		replyMarkup = markup.InlineKeyboard(
			markup.InlineButtonRow(
				markup.Callback("🎧 Unduh Audio (MP3)", fmt.Appendf([]byte{}, "mp3_%s", data.ID),
					markup.StyleBgPrimary()),
			),
		)
	}

	caption := media.MediaCaption(title)
	filename := fmt.Sprintf("%s.mp4", data.ID)

	// Kirim dengan dynamic stream
	videoMsgUpdates, err := mediaSender.SendDynamicStream(
		ctx, lc.Peer, fullStream, info, filename, caption, replyMarkup, lc.ReplyTo, thumbFile,
	)
	if err != nil {
		logger.Error("Gagal kirim video", zap.Error(err))
		log.LogError(ctx, "TikTok.SendVideo", err, "url="+url)
		if lc.ProgressMsgID != 0 {
			_ = EditLoadingMessage(ctx, client, lc.Peer, lc.ProgressMsgID, "❌ Gagal mengirim video.", logger)
		}
		return nil
	}

	var videoMsgID int
	if videoMsgUpdates != nil {
		if id, err := media.ExtractMessageID(videoMsgUpdates); err == nil {
			videoMsgID = id
		}
	}

	logger.Info("Video TikTok berhasil dikirim", zap.String("video_id", data.ID), zap.Int("msg_id", videoMsgID))

	// Cleanup tombol audio setelah 2 menit dengan context-aware goroutine
	if videoMsgID != 0 && data.AudioURL != "" && data.ID != "" {
		safeGo("tt-audio-cleanup", func() { scheduleAudioButtonCleanup(client, lc.Peer, videoMsgID, data.ID, logger) })
	} else if data.AudioURL != "" && data.ID != "" {
		safeGo("tt-audio-cache-cleanup", func() { scheduleAudioCacheCleanup(data.ID) })
	}

	return nil
}

// scheduleAudioButtonCleanup dengan context-aware cleanup
func scheduleAudioButtonCleanup(client *tg.Client, peer tg.InputPeerClass, msgID int, videoID string, logger *zap.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	select {
	case <-time.After(2 * time.Minute):
		// Timeout cleanup selesai, edit tombol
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
					logger.Warn("FloodWait saat hapus tombol audio", zap.Duration("wait", d))
					select {
					case <-time.After(d + time.Second):
						continue
					case <-editCtx.Done():
						logger.Warn("Gagal menghapus tombol audio (timeout)", zap.Int("msg_id", msgID))
						cache.DeleteAudio(videoID)
						return
					}
				}
				logger.Warn("Gagal menghapus tombol audio", zap.Int("msg_id", msgID), zap.Error(err))
				cache.DeleteAudio(videoID)
				return
			}
			break
		}

		cache.DeleteAudio(videoID)
		logger.Info("Tombol audio dihapus otomatis", zap.Int("msg_id", msgID))

	case <-ctx.Done():
		// Context dibatalkan
		cache.DeleteAudio(videoID)
	}
}

// scheduleAudioCacheCleanup dengan context-aware cleanup
func scheduleAudioCacheCleanup(videoID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	select {
	case <-time.After(2 * time.Minute):
		cache.DeleteAudio(videoID)
	case <-ctx.Done():
		cache.DeleteAudio(videoID)
	}
}

// albumImageUA dan albumImageMaxBytes dipakai saat mengunduh gambar album.
// CDN TikTok/Instagram sering menolak request tanpa User-Agent browser.
const (
	albumImageUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	albumImageMaxBytes = 20 << 20
)

// kirimAlbumStream dengan support replyTo untuk grup
func kirimAlbumStream(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, title string, imageURLs []string, replyTo *tg.InputReplyToMessage, logger *zap.Logger) error {
	if len(imageURLs) == 0 {
		return nil
	}

	mediaSender := media.NewMediaSender(client)

	const maxAlbumSize = 10
	batches := splitIntoBatches(imageURLs, maxAlbumSize)
	httpClient := &http.Client{Timeout: 40 * time.Second}

	for batchIdx, batch := range batches {
		readers := make([]io.Reader, 0, len(batch))
		filenames := make([]string, 0, len(batch))
		captions := make([]media.Caption, 0, len(batch))

		for i, imgURL := range batch {
			req, err := http.NewRequestWithContext(ctx, "GET", imgURL, nil)
			if err != nil {
				logger.Warn("Gagal buat request", zap.Error(err))
				continue
			}
			req.Header.Set("User-Agent", albumImageUA)
			req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif,*/*;q=0.8")

			resp, err := httpClient.Do(req)
			if err != nil {
				logger.Warn("Gagal download gambar", zap.String("url", imgURL), zap.Error(err))
				continue
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, albumImageMaxBytes))
			_ = resp.Body.Close()
			if err != nil {
				logger.Warn("Gagal baca body gambar", zap.Error(err))
				continue
			}
			if resp.StatusCode != http.StatusOK {
				logger.Warn("CDN gambar album menolak request",
					zap.String("url", imgURL), zap.Int("status", resp.StatusCode))
				continue
			}

			// Normalisasi ke JPEG tanpa alpha. jpeg.Encode biasa membuang
			// kanal alpha apa adanya, sehingga area transparan (WebP/PNG)
			// tampil hitam di Telegram. ProcessAndValidateImageBytes
			// me-flatten alpha ke putih, resize, dan memastikan hasilnya
			// JPEG valid.
			jpegBytes, convErr := media.ProcessAndValidateImageBytes(bytes.NewReader(body), logger)
			if convErr != nil {
				logger.Warn("Gagal normalisasi gambar album, dilewati",
					zap.String("url", imgURL), zap.Error(convErr))
				continue
			}

			readers = append(readers, bytes.NewReader(jpegBytes))
			filenames = append(filenames, fmt.Sprintf("tiktok_%d_%d.jpg", batchIdx, i))
			if batchIdx == 0 && i == 0 {
				captions = append(captions, media.MediaCaption(title))
			} else {
				captions = append(captions, media.Caption{})
			}
		}

		if len(readers) == 0 {
			logger.Warn("Tidak ada gambar untuk batch", zap.Int("batch", batchIdx))
			continue
		}

		if err := mediaSender.SendPhotoAlbumStream(ctx, peer, readers, filenames, captions, replyTo); err != nil {
			logger.Error("Gagal kirim album batch", zap.Int("batch", batchIdx), zap.Error(err))
		}

		if batchIdx < len(batches)-1 {
			time.Sleep(1 * time.Second)
		}
	}
	return nil
}

func splitIntoBatches(items []string, size int) [][]string {
	var batches [][]string
	for i := 0; i < len(items); i += size {
		end := min(i+size, len(items))
		batches = append(batches, items[i:end])
	}
	return batches
}
