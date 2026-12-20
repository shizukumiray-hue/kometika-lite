package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"go.uber.org/zap"

	"kometika-lite/internal/api"
	"kometika-lite/internal/assets"
	"kometika-lite/internal/log"
)

func (m *MediaSender) SendSmartMedia(
	ctx context.Context,
	peer tg.InputPeerClass,
	targetURL string,
	thumbnailURL string,
	caption Caption,
	replyMarkup tg.ReplyMarkupClass,
	replyTo *tg.InputReplyToMessage,
) (tg.UpdatesClass, error) {
	rawStream, _, err := api.GetVideoStream(ctx, targetURL)
	if err != nil {
		return nil, fmt.Errorf("gagal mengambil stream: %w", err)
	}
	defer func() { _ = rawStream.Close() }()

	info, fullStream, err := api.DetectAndClassifyStream(rawStream)
	if err != nil {
		return nil, fmt.Errorf("gagal mendeteksi tipe file: %w", err)
	}

	if !api.IsSupportedSmartMedia(info) {
		return nil, fmt.Errorf(
			"konten bukan media yang didukung: mime=%s category=%s",
			info.MimeType,
			info.Category,
		)
	}

	// Khusus image:
	// Proses langsung ke bytes dan simpan ke struct info
	// untuk dikirim via m.up.FromBytes() agar ukuran file presisi.
	if info.Category == api.ContentImage {
		photoBytes, err := ProcessAndValidateImageBytes(fullStream, nil)
		if err != nil {
			return nil, fmt.Errorf("gagal memproses image: %w", err)
		}

		// Simpan bytes untuk nanti digunakan di SendDynamicStream
		info.ImageBytes = photoBytes
		info.MimeType = "image/jpeg"
		info.Extension = ".jpg"
		info.Category = api.ContentImage
	}

	if info.MimeType == "" {
		info.MimeType = "application/octet-stream"
	}

	ext := info.Extension
	if ext == "" {
		ext = ".bin"
	}

	filename := "download" + ext

	var thumb tg.InputFileClass

	tryProcessThumb := func(url string) tg.InputFileClass {
		if url == "" {
			return nil
		}

		thumbBytes, err := api.GetThumbnailWithProxyFallback(ctx, url)
		if err != nil || len(thumbBytes) == 0 {
			return nil
		}

		uploadedThumb, err := m.UploadThumbnail(ctx, thumbBytes)
		if err != nil {
			return nil
		}

		return uploadedThumb
	}

	// Thumbnail custom paling berguna untuk video/audio.
	// Untuk image tidak wajib karena image-nya sendiri sudah menjadi file JPEG.
	if info.Category == api.ContentVideo || info.Category == api.ContentAudio {
		thumb = tryProcessThumb(thumbnailURL)

		// Jika thumbnail custom gagal, gunakan embedded default
		if thumb == nil {
			uploadedThumb, err := m.UploadThumbnail(ctx, assets.DefaultThumbnail)
			if err == nil {
				thumb = uploadedThumb
			}
		}
	}

	return m.SendDynamicStream(
		ctx,
		peer,
		fullStream,
		info,
		filename,
		caption,
		replyMarkup,
		replyTo,
		thumb,
	)
}

func (m *MediaSender) SendDynamicStream(
	ctx context.Context,
	peer tg.InputPeerClass,
	reader io.Reader,
	info api.ContentTypeInfo,
	filename string,
	caption Caption,
	replyMarkup tg.ReplyMarkupClass,
	replyTo *tg.InputReplyToMessage,
	thumbFile tg.InputFileClass,
) (tg.UpdatesClass, error) {

	// Foto yang datang langsung sebagai stream (tanpa pra-proses di
	// SendSmartMedia) dinormalkan lebih dulu. Dengan begitu jalur photo
	// maupun fallback dokumen selalu punya JPEG valid untuk thumbnail.
	if info.Category == api.ContentImage && len(info.ImageBytes) == 0 {
		raw, readErr := io.ReadAll(reader)
		if readErr != nil {
			return nil, fmt.Errorf("gagal membaca stream gambar: %w", readErr)
		}
		reader = bytes.NewReader(raw)
		if safe, procErr := ProcessAndValidateImageBytes(bytes.NewReader(raw), nil); procErr == nil {
			info.ImageBytes = safe
			info.MimeType = "image/jpeg"
			if !strings.HasSuffix(strings.ToLower(filename), ".jpg") {
				filename = "download.jpg"
			}
		}
	}

	// Video tanpa thumbnail tampil sebagai file biasa tanpa preview.
	// Pakai thumbnail bawaan bila pemanggil tidak menyiapkan thumbnail.
	if thumbFile == nil && info.Category == api.ContentVideo {
		log.LogWarn(ctx, "MediaSender.SendDynamicStream",
			"Cover video tidak tersedia, memakai thumbnail bawaan", "File: "+filename)
		if t, err := m.UploadThumbnail(ctx, assets.DefaultThumbnail); err == nil {
			thumbFile = t
		}
	}

	var file tg.InputFileClass
	var err error

	// Fix PHOTO_SAVE_FILE_INVALID:
	// Untuk image, pastikan ukuran file terdeteksi secara pasti via FromBytes
	if info.Category == api.ContentImage && len(info.ImageBytes) > 0 {
		file, err = m.up.FromBytes(ctx, filename, info.ImageBytes)
	} else {
		file, err = m.up.FromReader(ctx, filename, reader)
	}

	if err != nil {
		return nil, fmt.Errorf("upload media gagal: %w", err)
	}

	var media tg.InputMediaClass

	switch info.Category {
	case api.ContentImage:
		// Upload dan daftarkan foto terlebih dahulu
		uploadedMedia, err := m.api.MessagesUploadMedia(ctx, &tg.MessagesUploadMediaRequest{
			Peer: peer,
			Media: &tg.InputMediaUploadedPhoto{
				File: file,
			},
		})
		if err != nil {
			// Fallback: Telegram menolak file sebagai foto (format/dimensi
			// tidak didukung, mis. WebP ekstrem). File sudah ter-upload;
			// kirim ulang sebagai dokumen biasa supaya tetap sampai ke user.
			docMedia := &tg.InputMediaUploadedDocument{
				File:     file,
				MimeType: info.MimeType,
				Attributes: []tg.DocumentAttributeClass{
					&tg.DocumentAttributeFilename{FileName: filename},
				},
			}
			if thumbFile != nil {
				docMedia.SetThumb(thumbFile)
			}
			// Foto yang ditolak Telegram tetap punya preview saat dikirim
			// sebagai dokumen: pakai thumbnail dari bytes foto yang sudah
			// divalidasi (bukan file asli berukuran penuh).
			if thumbFile == nil && len(info.ImageBytes) > 0 {
				if t, tErr := m.UploadThumbnail(ctx, info.ImageBytes); tErr == nil {
					docMedia.SetThumb(t)
				}
			}
			fRnd, fErr := RandomID()
			if fErr != nil {
				return nil, fmt.Errorf("registrasi foto gagal: %w", err)
			}
			fReq := &tg.MessagesSendMediaRequest{
				Peer:        peer,
				Media:       docMedia,
				Message:     caption.Text,
				RandomID:    fRnd,
				ReplyMarkup: replyMarkup,
			}
			if len(caption.Entities) > 0 {
				fReq.SetEntities(caption.Entities)
			}
			if replyTo != nil {
				fReq.SetReplyTo(replyTo)
			}
			if _, fErr := m.api.MessagesSendMedia(ctx, fReq); fErr != nil {
				return nil, fmt.Errorf("registrasi foto gagal: %w (fallback dokumen: %v)", err, fErr)
			}
			return nil, nil
		}
		msgMedia, ok := uploadedMedia.(*tg.MessageMediaPhoto)
		if !ok {
			return nil, fmt.Errorf("tipe media tidak valid untuk foto")
		}
		photo, ok := msgMedia.Photo.(*tg.Photo)
		if !ok {
			return nil, fmt.Errorf("tipe foto tidak valid")
		}
		media = &tg.InputMediaPhoto{
			ID: &tg.InputPhoto{
				ID:            photo.ID,
				AccessHash:    photo.AccessHash,
				FileReference: photo.FileReference,
			},
		}
	default:
		// Untuk video, audio, dan lainnya gunakan InputMediaUploadedDocument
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
			// Durasi/W/H asli tidak tersedia karena media dikirim sebagai
			// stream tanpa file lokal (tanpa ffprobe). Biarkan 0: Telegram
			// memakai nilai ini, sedangkan durasi palsu (48 jam) membuat
			// video tampil salah di UI.
			videoAttr := &tg.DocumentAttributeVideo{
				SupportsStreaming: strings.HasPrefix(info.MimeType, "video/"),
			}
			attrs = append(attrs, videoAttr)

		case api.ContentAudio:
			attrs = append(attrs, &tg.DocumentAttributeAudio{})
		}

		attrs = append(attrs, &tg.DocumentAttributeFilename{
			FileName: filename,
		})

		doc.Attributes = attrs
		media = doc
	}

	randID, err := RandomID()
	if err != nil {
		return nil, fmt.Errorf("generate random id: %w", err)
	}

	req := &tg.MessagesSendMediaRequest{
		Peer:        peer,
		Media:       media,
		Message:     caption.Text,
		RandomID:    randID,
		ReplyMarkup: replyMarkup,
	}
	if len(caption.Entities) > 0 {
		req.SetEntities(caption.Entities)
	}

	if replyTo != nil {
		req.SetReplyTo(replyTo)
	}

	for {
		res, err := m.api.MessagesSendMedia(ctx, req)
		if err != nil {
			if d, ok := tgerr.AsFloodWait(err); ok {
				warnMsg := fmt.Sprintf(
					"Bot terkena limit Telegram! Menahan proses selama %v detik.",
					d.Seconds(),
				)

				log.LogWarn(
					ctx,
					"MediaSender.SendDynamicStream",
					warnMsg,
					"File: "+filename,
				)

				select {
				case <-time.After(d + time.Second):
					continue

				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}

			return nil, fmt.Errorf("kirim media gagal: %w", err)
		}

		return res, nil
	}
}

func (m *MediaSender) UploadThumbnail(ctx context.Context, data []byte) (tg.InputFileClass, error) {
	if len(data) == 0 {
		return nil, nil
	}

	// Thumbnail Telegram harus JPEG berukuran kecil. Cover dari CDN bisa
	// berupa WebP/PNG atau beresolusi besar sehingga ditolak / tidak tampil.
	safe, err := ProcessThumbnailBytes(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("thumbnail tidak valid: %w", err)
	}

	return m.up.FromBytes(ctx, "thumb.jpg", safe)
}

// PrepareThumbnail mengunduh thumbnail dari URL, menormalkannya ke JPEG
// yang ramah Telegram, lalu mengunggahnya. Nil dikembalikan bila URL kosong
// atau proses gagal, sehingga pemanggil bisa memakai fallback.
func (m *MediaSender) PrepareThumbnail(ctx context.Context, url string) tg.InputFileClass {
	if url == "" {
		return nil
	}

	thumbBytes, err := api.GetThumbnailWithProxyFallback(ctx, url)
	if err != nil {
		zap.L().Warn("Gagal ambil thumbnail", zap.String("url", url), zap.Error(err))
		return nil
	}
	if len(thumbBytes) == 0 {
		return nil
	}

	thumbFile, err := m.UploadThumbnail(ctx, thumbBytes)
	if err != nil {
		zap.L().Warn("Gagal upload thumbnail", zap.String("url", url), zap.Error(err))
		return nil
	}

	return thumbFile
}
