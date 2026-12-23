package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"kometika-lite/internal/api"
	"kometika-lite/internal/api/terabox"
	"kometika-lite/internal/cache"
	"kometika-lite/internal/commands"
	"kometika-lite/internal/config"
	"kometika-lite/internal/db"
	"kometika-lite/internal/log"
	"kometika-lite/internal/media"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/joho/godotenv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	logger   *zap.Logger
	jobQueue chan func()

	// buildVersion diisi saat build via -ldflags (GitHub Actions)
	buildVersion = "dev"
)

const (
	maxWorkers   = 200
	jobQueueSize = 1000
)

func initLogger() {
	file := newRotatingFile("mybot.log", 50<<20)
	writeSyncer := zapcore.AddSync(file)

	encoderCfg := zap.NewProductionEncoderConfig()
	encoderCfg.TimeKey = "time"
	encoderCfg.EncodeTime = zapcore.ISO8601TimeEncoder
	encoder := zapcore.NewJSONEncoder(encoderCfg)

	// Level log bisa diatur lewat .env: debug|info|warn|error.
	// Default debug agar perilaku lama tidak berubah.
	level := zapcore.DebugLevel
	if raw := strings.TrimSpace(os.Getenv("LOG_LEVEL")); raw != "" {
		if parsed, err := zapcore.ParseLevel(raw); err == nil {
			level = parsed
		}
		// Typo di .env tidak boleh menggagalkan startup: pakai level default.
	}

	core := zapcore.NewCore(encoder, writeSyncer, level)
	logger = zap.New(core)
	zap.ReplaceGlobals(logger)
}

func cleanupTmpFiles() {
	dir := os.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-6 * time.Hour)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "terabox_") &&
			!strings.HasPrefix(name, "TeraboxBatch_") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if e.IsDir() {
			if err := os.RemoveAll(filepath.Join(dir, name)); err == nil {
				logger.Info("Direktori sementara lama dibersihkan", zap.String("name", name))
			}
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			logger.Info("File sementara lama dibersihkan", zap.String("name", name))
		}
	}
}

type rotatingFile struct {
	*os.File
	path string
	max  int64
	size int64
}

func newRotatingFile(path string, maxBytes int64) *rotatingFile {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		panic(err)
	}
	fi, err := f.Stat()
	var size int64
	if err == nil {
		size = fi.Size()
	}
	return &rotatingFile{File: f, path: path, max: maxBytes, size: size}
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	if r.size+int64(len(p)) > r.max {
		r.rotate()
	}
	n, err := r.File.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) rotate() {
	_ = r.Sync()
	_ = r.Close()
	_ = os.Remove(r.path + ".1")
	_ = os.Rename(r.path, r.path+".1")
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		panic(err)
	}
	r.File = f
	r.size = 0
}

func recoverLog(ctx context.Context, name string) {
	if r := recover(); r != nil {
		logger.Error("Panic di handler "+name,
			zap.Any("recover", r),
			zap.Stack("stack"),
		)
	}
}

func startWorkerPool(ctx context.Context, wg *sync.WaitGroup) {
	for i := range maxWorkers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for {
				select {
				case job := <-jobQueue:
					if job == nil {
						return
					}
					func() {
						defer func() {
							if r := recover(); r != nil {
								logger.Error("Worker panic", zap.Int("worker", workerID), zap.Any("recover", r))
							}
						}()
						job()
					}()
				case <-ctx.Done():
					return
				}
			}
		}(i)
	}
	logger.Info("Worker pool started", zap.Int("workers", maxWorkers), zap.Int("queue_size", jobQueueSize))
}

func enqueueJob(job func()) {
	select {
	case jobQueue <- job:
	default:
		logger.Warn("Job queue full, dropping task")
	}
}

func getUserIDFromMsg(msg *tg.Message) int64 {
	if peer, ok := msg.PeerID.(*tg.PeerUser); ok {
		return peer.UserID
	}
	return 0
}

// handleAutoDownload menerima satu URL platform yang sudah tervalidasi dan
// mendispatch-nya ke handler sesuai platform, di luar loop update (worker pool).
// Pemilihan URL dari teks pesan dilakukan di handleMessage via ExtractSupportedURLs.
func handleAutoDownload(ctx context.Context, url string, tgClient *tg.Client, msg *tg.Message, entities tg.Entities) {
	_ = ctx
	platform := config.DetectPlatform(url)
	// run menjalankan handler di worker pool dengan context terpisah dari
	// siklus update, sehingga unduhan tetap jalan walau update handler selesai.
	run := func(handler func(bgCtx context.Context) error, name string) {
		enqueueJob(func() {
			bgCtx := context.Background()
			if err := handler(bgCtx); err != nil {
				logger.Error("Auto "+name+" error", zap.Error(err))
				log.LogError(bgCtx, "Handle"+name, err,
					fmt.Sprintf("URL: %s", url),
					fmt.Sprintf("UserID: %d", getUserIDFromMsg(msg)),
				)
			}
		})
	}

	switch platform {
	case "tiktok":
		run(func(bgCtx context.Context) error {
			return commands.HandleTikTok(bgCtx, tgClient, msg, entities, url, logger)
		}, "TikTok")
	case "instagram":
		run(func(bgCtx context.Context) error {
			return commands.HandleInstagram(bgCtx, tgClient, msg, entities, url, logger)
		}, "Instagram")
	case "facebook":
		run(func(bgCtx context.Context) error {
			return commands.HandleFacebook(bgCtx, tgClient, msg, entities, url, logger)
		}, "Facebook")
	case "twitter":
		run(func(bgCtx context.Context) error {
			return commands.HandleTwitter(bgCtx, tgClient, msg, entities, url, logger)
		}, "Twitter")
	case "terabox":
		run(func(bgCtx context.Context) error { return commands.HandleTerabox(bgCtx, tgClient, msg, entities, url) }, "Terabox")
	case "mediafire":
		run(func(bgCtx context.Context) error {
			return commands.HandleMediaFire(bgCtx, tgClient, msg, entities, url, logger)
		}, "MediaFire")
	}
}

func getUserFromMessage(ctx context.Context, tgClient *tg.Client, msg *tg.Message, entities tg.Entities) *tg.User {
	if msg.FromID != nil {
		switch peer := msg.FromID.(type) {
		case *tg.PeerUser:
			if u, exists := entities.Users[peer.UserID]; exists {
				return u
			}
			users, err := tgClient.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUser{UserID: peer.UserID}})
			if err == nil && len(users) > 0 {
				if u, ok := users[0].(*tg.User); ok {
					return u
				}
			}
			return &tg.User{ID: peer.UserID}
		}
	}

	switch peer := msg.PeerID.(type) {
	case *tg.PeerUser:
		if u, exists := entities.Users[peer.UserID]; exists {
			return u
		}
		users, err := tgClient.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUser{UserID: peer.UserID}})
		if err == nil && len(users) > 0 {
			if u, ok := users[0].(*tg.User); ok {
				return u
			}
		}
		return &tg.User{ID: peer.UserID}
	}
	return nil
}

func logUserAction(user *tg.User, action, text string) {
	if user == nil || action == "" {
		return
	}
	username := user.Username
	if username == "" {
		username = user.FirstName
	}
	logger.Info("User action",
		zap.String("username", "@"+username),
		zap.Int64("user_id", user.ID),
		zap.String("action", action),
		zap.String("message", text),
	)
}

func handleCommand(ctx context.Context, tgClient *tg.Client, msg *tg.Message, entities tg.Entities, user *tg.User, rootID int64, botUsername string, text string) error {
	var cmd string
	var args []string
	found := false

	for _, prefix := range []string{"/", ".", "!"} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			parts := strings.Fields(rest)
			if len(parts) > 0 {
				rawCmd := strings.ToLower(parts[0])
				cmdParts := strings.SplitN(rawCmd, "@", 2)
				cmd = cmdParts[0]

				if len(cmdParts) > 1 {
					targetUsername := cmdParts[1]
					expectedUsername := strings.ToLower(strings.TrimPrefix(botUsername, "@"))
					if targetUsername != expectedUsername {
						return nil
					}
				}

				args = parts[1:]
				found = true
				break
			}
		}
	}

	if !found {
		return nil
	}

	logUserAction(user, cmd, text)

	router := commands.NewCommandRouter(tgClient, rootID, botUsername, logger)

	needsAsync := []string{"dl", "start", "fiture", "features", "liststatus", "status", "on", "off", "help", "menu", "getlog", "guestmode", "guest", "speedtest", "testspeed", "uptime"}
	for _, asyncCmd := range needsAsync {
		if cmd == asyncCmd {
			enqueueJob(func() {
				bgCtx := context.Background()
				if err := router.RouteCommand(bgCtx, msg, entities, user, cmd, args); err != nil {
					logger.Error("Command error", zap.String("cmd", cmd), zap.Error(err))
				}
			})
			return nil
		}
	}

	return router.RouteCommand(ctx, msg, entities, user, cmd, args)
}

func loadConfig() {
	_ = godotenv.Load()

	// Fallback baca config.json jika .env tidak ada atau variabel kosong
	jsonFiles := []string{"config.json", "setting.json", "settings.json"}
	for _, f := range jsonFiles {
		if data, err := os.ReadFile(f); err == nil {
			var conf map[string]interface{}
			if err := json.Unmarshal(data, &conf); err == nil {
				for k, v := range conf {
					envKey := strings.ToUpper(k)
					if os.Getenv(envKey) == "" {
						_ = os.Setenv(envKey, fmt.Sprintf("%v", v))
					}
				}
				break
			}
		}
	}
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	loadConfig()

	initLogger()
	// Arahkan log paket Terabox ke file. Tanpa injeksi ini paket tersebut
	// memakai logger default yang mencetak ke stderr (terminal).
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TERABOX_LOG")), "off") {
		terabox.SetLogger(zap.NewNop())
	} else {
		terabox.SetLogger(logger)
	}
	cleanupTmpFiles()
	defer func() { _ = logger.Sync() }()
	db.InitDB("kometika_bot.db")
	defer func() { _ = db.DB.Close() }()

	cache.StartJanitor()

	fm := config.GetFeatureManager()
	fm.LoadFromDB()

	jobQueue = make(chan func(), jobQueueSize)
	var wg sync.WaitGroup
	startWorkerPool(ctx, &wg)

	apiID, _ := strconv.Atoi(os.Getenv("TELEGRAM_API_ID"))
	apiHash := os.Getenv("TELEGRAM_API_HASH")
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	botUsername := os.Getenv("TELEGRAM_BOT_USERNAME")
	if botUsername == "" {
		logger.Warn("TELEGRAM_BOT_USERNAME belum diset di .env")
	}

	rootIDStr := os.Getenv("OWNER_ID")
	var rootID int64 = 0
	if rootIDStr != "" {
		var err error
		rootID, err = strconv.ParseInt(rootIDStr, 10, 64)
		if err != nil {
			logger.Warn("Invalid OWNER_ID", zap.Error(err))
		}
	}

	dispatcher := tg.NewUpdateDispatcher()
	client := telegram.NewClient(apiID, apiHash, telegram.Options{
		UpdateHandler:  dispatcher,
		SessionStorage: &session.FileStorage{Path: "session.json"},
	})

	dispatcher.OnNewMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewMessage) error {
		defer recoverLog(ctx, "OnNewMessage")
		return handleMessage(ctx, client.API(), update.Message, entities, rootID, botUsername)
	})
	dispatcher.OnNewChannelMessage(func(ctx context.Context, entities tg.Entities, update *tg.UpdateNewChannelMessage) error {
		defer recoverLog(ctx, "OnNewChannelMessage")
		return handleMessage(ctx, client.API(), update.Message, entities, rootID, botUsername)
	})
	dispatcher.OnBotCallbackQuery(func(ctx context.Context, entities tg.Entities, update *tg.UpdateBotCallbackQuery) error {
		defer recoverLog(ctx, "OnBotCallbackQuery")
		return handleCallbackQuery(ctx, client.API(), update, logger)
	})
	dispatcher.OnBotGuestChatQuery(func(ctx context.Context, e tg.Entities, upd *tg.UpdateBotGuestChatQuery) error {
		defer recoverLog(ctx, "OnBotGuestChatQuery")
		return commands.HandleBotGuestChatQuery(ctx, client.API(), upd, logger)
	})

	err := client.Run(ctx, func(ctx context.Context) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			for {
				_, authErr := client.Auth().Bot(ctx, botToken)
				if authErr == nil {
					break
				}
				if d, ok := tgerr.AsFloodWait(authErr); ok {
					logger.Warn("Auth FLOOD_WAIT, menunggu...", zap.Duration("wait", d))
					select {
					case <-time.After(d + time.Second):
						continue
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return authErr
			}
		}

		logGroupIDStr := os.Getenv("GROUP_ID")
		if logGroupIDStr != "" {
			logGroupID, err := strconv.ParseInt(logGroupIDStr, 10, 64)
			if err == nil {
				logPeer, err := getLogPeer(logGroupID)
				if err != nil {
					logger.Warn("Gagal dapatkan peer log group", zap.Error(err))
				} else {
					log.InitLogger(logPeer, client.API(), logger)
					log.LogInfo(ctx, "✅ Bot Kometika Lite started successfully")
				}
			}
		}

		// Validasi bot terdaftar sebagai guest bot (bot_guestchat flag)
		selfUsers, err := client.API().UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
		if err == nil && len(selfUsers) > 0 {
			if selfUser, ok := selfUsers[0].(*tg.User); ok {
				if selfUser.Bot && selfUser.BotGuestchat {
					logger.Info("Bot terdaftar sebagai guest bot (bot_guestchat aktif)")
				} else if selfUser.Bot && !selfUser.BotGuestchat {
					logger.Warn("Bot TIDAK terdaftar sebagai guest bot. Aktifkan Guest Mode via @BotFather agar fitur mention @username bekerja di grup.")
				}
			}
		}

		// Inisialisasi cache peer untuk upload media Guest Mode.
		chatID, cachePeer, err := getCachePeerFromEnv()
		if err != nil {
			logger.Warn("Cache group tidak diset: upload media guest mode tidak akan berjalan", zap.Error(err))
		} else {
			commands.InitGuestMode(cachePeer)
			logger.Info("Cache group untuk Guest Mode berhasil diinisialisasi", zap.Int64("chat_id", chatID))
			validateGroupPeer(ctx, client.API(), cachePeer, logger)
		}

		logger.Info("Bot Kometika Lite running", zap.String("version", buildVersion))
		<-ctx.Done()
		return ctx.Err()
	})
	cancel()
	wg.Wait()
	logger.Info("Bot shutdown gracefully")

	if err != nil {
		logger.Fatal("Client run error", zap.Error(err))
	}
}

func getLogPeer(chatID int64) (tg.InputPeerClass, error) {
	peer, _, err := resolveGroupPeer(chatID, os.Getenv("GROUP_HASH"))
	return peer, err
}

// resolveGroupPeer memetakan GROUP_ID (+ GROUP_HASH) ke InputPeer.
// Format yang diterima:
//
//	-100<id>          : supergroup/channel (format Bot API)
//	<id> + GROUP_HASH : supergroup/channel (format mentah dari /getid)
//	<id>              : basic group
//	-<id>             : basic group dalam format Bot API
//
// Nilai kedua yang dikembalikan adalah ID ternormalisasi ke format Bot API
// (-100... untuk channel) untuk keperluan log.
func resolveGroupPeer(chatID int64, accessHashStr string) (tg.InputPeerClass, int64, error) {
	// Prefix -100 pada ID supergroup/channel versi Bot API.
	const channelPrefix int64 = -1_000_000_000_000

	var accessHash int64
	hasHash := false
	if accessHashStr != "" {
		v, err := strconv.ParseInt(accessHashStr, 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("GROUP_HASH tidak valid: %w", err)
		}
		accessHash, hasHash = v, true
	}

	switch {
	case chatID < channelPrefix:
		// Sudah dalam format -100<id>.
		if !hasHash {
			return nil, 0, fmt.Errorf("GROUP_HASH tidak diset di .env untuk Channel/Supergroup")
		}
		return &tg.InputPeerChannel{
			ChannelID:  -(chatID - channelPrefix),
			AccessHash: accessHash,
		}, chatID, nil

	case chatID > 0:
		// /getid menampilkan ID channel mentah (positif) tanpa prefix -100.
		// Kalau GROUP_HASH diisi, maksudnya channel/supergroup, bukan basic group.
		if hasHash {
			return &tg.InputPeerChannel{
				ChannelID:  chatID,
				AccessHash: accessHash,
			}, channelPrefix - chatID, nil
		}
		return &tg.InputPeerChat{ChatID: chatID}, chatID, nil

	default:
		// Negatif tanpa prefix -100: basic group dalam format Bot API.
		if hasHash {
			return nil, 0, fmt.Errorf("GROUP_ID %d terlihat seperti basic group tetapi GROUP_HASH diisi: kosongkan GROUP_HASH, atau pakai -100<id> bila ini supergroup/channel", chatID)
		}
		return &tg.InputPeerChat{ChatID: -chatID}, chatID, nil
	}
}

// getCachePeerFromEnv membaca GROUP_ID/GROUP_HASH dari .env dan mengembalikan chatID + InputPeerClass untuk cache guest mode
func getCachePeerFromEnv() (int64, tg.InputPeerClass, error) {
	cacheGroupIDStr := os.Getenv("GROUP_ID")
	if cacheGroupIDStr == "" {
		return 0, nil, fmt.Errorf("GROUP_ID tidak diset di .env")
	}

	chatID, err := strconv.ParseInt(cacheGroupIDStr, 10, 64)
	if err != nil {
		return 0, nil, fmt.Errorf("GROUP_ID tidak valid: %w", err)
	}

	peer, normalizedID, err := resolveGroupPeer(chatID, os.Getenv("GROUP_HASH"))
	if err != nil {
		return 0, nil, err
	}
	return normalizedID, peer, nil
}

// validateGroupPeer memastikan peer grup cache benar-benar bisa diakses bot.
// Hanya untuk diagnosa: kegagalan tidak menghentikan bot, tetapi memberi pesan
// jelas di log daripada gagal diam-diam saat Guest Mode dipakai.
func validateGroupPeer(ctx context.Context, client *tg.Client, peer tg.InputPeerClass, logger *zap.Logger) {
	var (
		res   tg.MessagesChatsClass
		err   error
		label string
	)
	switch p := peer.(type) {
	case *tg.InputPeerChannel:
		label = fmt.Sprintf("channel %d", p.ChannelID)
		res, err = client.ChannelsGetChannels(ctx, []tg.InputChannelClass{
			&tg.InputChannel{ChannelID: p.ChannelID, AccessHash: p.AccessHash},
		})
	case *tg.InputPeerChat:
		label = fmt.Sprintf("chat %d", p.ChatID)
		res, err = client.MessagesGetChats(ctx, []int64{p.ChatID})
	default:
		return
	}
	if err != nil {
		logger.Warn("Peer grup tidak bisa diakses: periksa GROUP_ID/GROUP_HASH dan pastikan bot masih anggota grup",
			zap.String("peer", label),
			zap.Error(err),
		)
		return
	}
	logger.Info("Peer grup tervalidasi", zap.String("peer", label), zap.String("judul", chatTitleFromChats(res)))
}

// chatTitleFromChats mengambil judul chat pertama dari hasil messages.getChats
// atau channels.getChannels.
func chatTitleFromChats(res tg.MessagesChatsClass) string {
	var chats []tg.ChatClass
	switch v := res.(type) {
	case *tg.MessagesChats:
		chats = v.Chats
	case *tg.MessagesChatsSlice:
		chats = v.Chats
	}
	if len(chats) == 0 {
		return ""
	}
	switch c := chats[0].(type) {
	case *tg.Chat:
		return c.Title
	case *tg.Channel:
		return c.Title
	}
	return ""
}

func handleMessage(ctx context.Context, tgClient *tg.Client, msgClass tg.MessageClass, entities tg.Entities, rootID int64, botUsername string) error {
	msg, ok := msgClass.(*tg.Message)
	if !ok || msg.Message == "" {
		return nil
	}
	text := msg.Message

	isCommand := false
	for _, prefix := range []string{"/", ".", "!", "#"} {
		if strings.HasPrefix(text, prefix) {
			isCommand = true
			break
		}
	}

	isBotMention := false
	for _, entity := range msg.Entities {
		if mention, ok := entity.(*tg.MessageEntityMention); ok {
			// Offset entity Telegram bersatuan UTF-16; potong via TextRange agar
			// aman saat pesan memuat emoji/huruf non-BMP.
			if mentionedText, ok := config.TextRange(text, mention.Offset, mention.Length); ok {
				targetUsername := botUsername
				if !strings.HasPrefix(targetUsername, "@") {
					targetUsername = "@" + targetUsername
				}
				if strings.EqualFold(mentionedText, targetUsername) {
					isBotMention = true
					break
				}
			}
		}
	}
	_, isPrivate := msg.PeerID.(*tg.PeerUser)

	// Ekstraksi URL berlapis: entity URL/TextURL -> regex http(s)/www -> domain
	// telanjang, lalu hanya URL platform yang dikenali yang masuk handler.
	// Hasilnya sudah dinormalisasi, unik, dan dibatasi MaxURLsPerMessage.
	supportedURLs := config.ExtractSupportedURLs(text, msg.Entities)

	// Simpan URL grup terakhir per pesan: update reply hanya membawa ID pesan,
	// jadi isi pesan yang dibalas harus diingat sendiri (lihat reply_url.go).
	if !isPrivate && len(supportedURLs) > 0 {
		cache.SetReplyURL(peerIDToInt64(msg.PeerID), msg.ID, supportedURLs[0])
	}

	if !isCommand && isPrivate {
		// Di chat privat semua URL platform yang terdeteksi diproses.
		for _, u := range supportedURLs {
			handleAutoDownload(ctx, u, tgClient, msg, entities)
		}
		if len(supportedURLs) == 0 {
			// Fallback perilaku lama: teks bisa berisi URL multi-baris atau
			// format aneh yang lolos dari ekstraksi berlapis.
			if config.IsSupportedURL(strings.TrimSpace(text)) {
				handleAutoDownload(ctx, strings.TrimSpace(text), tgClient, msg, entities)
			}
		}
		return nil
	}

	user := getUserFromMessage(ctx, tgClient, msg, entities)
	if isCommand {
		return handleCommand(ctx, tgClient, msg, entities, user, rootID, botUsername, text)
	}
	if isBotMention {
		// Di grup, bot yang di-mention memproses URL platform pertama.
		if len(supportedURLs) > 0 {
			handleAutoDownload(ctx, supportedURLs[0], tgClient, msg, entities)
			return nil
		}
		// Tidak ada URL di pesan trigger: coba URL dari pesan yang di-reply.
		if url, ok := repliedSupportedURL(msg); ok {
			logger.Info("URL ditemukan dari pesan reply", zap.String("url", url))
			handleAutoDownload(ctx, url, tgClient, msg, entities)
		}
		return nil
	}
	return nil
}

// peerIDToInt64 mengubah peer Telegram menjadi ID numerik untuk key cache.
func peerIDToInt64(peer tg.PeerClass) int64 {
	switch p := peer.(type) {
	case *tg.PeerUser:
		return p.UserID
	case *tg.PeerChat:
		return p.ChatID
	case *tg.PeerChannel:
		return p.ChannelID
	}
	return 0
}

// repliedSupportedURL mengambil URL dari pesan yang di-reply lewat cache
// pesan grup terakhir. Mengembalikan false bila pesan itu bukan pesan URL
// yang pernah diterima bot (mis. teks biasa atau sudah kedaluwarsa).
func repliedSupportedURL(msg *tg.Message) (string, bool) {
	reply, ok := msg.ReplyTo.(*tg.MessageReplyHeader)
	if !ok || reply.ReplyToMsgID == 0 {
		return "", false
	}
	chatID := peerIDToInt64(msg.PeerID)
	if chatID == 0 {
		return "", false
	}
	return cache.GetReplyURL(chatID, reply.ReplyToMsgID)
}

func handleCallbackQuery(ctx context.Context, tgClient *tg.Client, query *tg.UpdateBotCallbackQuery, logger *zap.Logger) error {
	data := query.Data

	if bytes.HasPrefix(data, []byte("tb_")) {
		peer, err := getPeerFromCallback(ctx, tgClient, query)
		if err != nil {
			logger.Error("Gagal dapat peer dari callback Terabox", zap.Error(err))
			return nil
		}
		return commands.HandleTeraboxCallback(context.Background(), tgClient, peer, query.MsgID, query, logger)
	}

	if !bytes.HasPrefix(data, []byte("mp3_")) {
		return nil
	}

	videoID := string(bytes.TrimPrefix(data, []byte("mp3_")))
	audioURL, title, musicName, ok := cache.GetAudio(videoID)
	if !ok {
		answer := &tg.MessagesSetBotCallbackAnswerRequest{
			QueryID:   query.QueryID,
			Message:   "❌ Link audio sudah kadaluarsa. Silakan minta ulang video TikTok.",
			CacheTime: 10,
		}
		_, _ = tgClient.MessagesSetBotCallbackAnswer(ctx, answer)
		return nil
	}

	peer, err := getPeerFromCallback(ctx, tgClient, query)
	if err != nil {
		logger.Error("Gagal dapat peer dari callback", zap.Error(err))
		return nil
	}

	answer := &tg.MessagesSetBotCallbackAnswerRequest{
		QueryID:   query.QueryID,
		Message:   "⏳ Mengunduh audio, mohon tunggu...",
		CacheTime: 5,
	}
	_, _ = tgClient.MessagesSetBotCallbackAnswer(ctx, answer)

	bgCtx := context.Background()
	stream, _, err := api.GetAudioStream(bgCtx, audioURL)
	if err != nil {
		logger.Error("Gagal download audio", zap.Error(err))
		commands.SendAutoDeleteText(ctx, tgClient, peer, "❌ Gagal mengunduh audio.")
		return nil
	}
	defer func() { _ = stream.Close() }()
	mediaSender := media.NewMediaSender(tgClient)

	filename := fmt.Sprintf("%s.mp3", videoID)
	caption := fmt.Sprintf("🎵 %s - %s", musicName, title)
	if len(caption) > 200 {
		caption = caption[:200]
	}
	replyTo := &tg.InputReplyToMessage{
		ReplyToMsgID: query.MsgID,
	}

	err = mediaSender.SendAudioStream(bgCtx, peer, stream, filename, title, musicName, caption, nil, replyTo)
	if err != nil {
		logger.Error("Gagal kirim audio", zap.Error(err))
		commands.SendAutoDeleteText(ctx, tgClient, peer, "❌ Gagal mengunduh audio.")
		return nil
	}

	logger.Info("Audio berhasil dikirim", zap.String("video_id", videoID))
	return nil
}

func getPeerFromCallback(ctx context.Context, tgClient *tg.Client, query *tg.UpdateBotCallbackQuery) (tg.InputPeerClass, error) {
	switch p := query.Peer.(type) {
	case *tg.PeerUser:
		users, err := tgClient.UsersGetUsers(ctx, []tg.InputUserClass{
			&tg.InputUser{UserID: p.UserID},
		})
		if err != nil || len(users) == 0 {
			return nil, err
		}
		u, ok := users[0].(*tg.User)
		if !ok || u.AccessHash == 0 {
			return nil, fmt.Errorf("user %d tidak valid dari callback", p.UserID)
		}
		return &tg.InputPeerUser{UserID: u.ID, AccessHash: u.AccessHash}, nil
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: p.ChatID}, nil
	case *tg.PeerChannel:
		ch, err := tgClient.ChannelsGetChannels(ctx, []tg.InputChannelClass{
			&tg.InputChannel{ChannelID: p.ChannelID},
		})
		if err != nil || len(ch.GetChats()) == 0 {
			return nil, err
		}
		c, ok := ch.GetChats()[0].(*tg.Channel)
		if !ok || c.AccessHash == 0 {
			return nil, fmt.Errorf("channel %d tidak valid dari callback", p.ChannelID)
		}
		return &tg.InputPeerChannel{ChannelID: c.ID, AccessHash: c.AccessHash}, nil
	}
	return nil, nil
}
