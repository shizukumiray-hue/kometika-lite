package api

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sardanioss/httpcloak/client"
	"go.uber.org/zap"
)

const (
	defaultStreamTimeout = 10 * time.Minute
	defaultHeadTimeout   = 1 * time.Minute
)

// contextBody memastikan cancel() terpanggil saat stream ditutup.
type contextBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *contextBody) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

func validateURL(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme %q", parsed.Scheme)
	}

	if parsed.Host == "" {
		return nil, fmt.Errorf("missing host in URL")
	}

	return parsed, nil
}

func parseContentLength(resp *client.Response) int64 {
	cl, err := strconv.ParseInt(resp.GetHeader("Content-Length"), 10, 64)
	if err != nil {
		return -1
	}
	return cl
}

func baseReferer(u *url.URL) string {
	return u.Scheme + "://" + u.Host + "/"
}

type VideoClient struct {
	httpClient    *client.Client
	logger        *zap.SugaredLogger
	streamTimeout time.Duration
}

func NewVideoClient(profile string, log *zap.Logger) *VideoClient {
	return NewVideoClientWithTimeout(profile, log, defaultStreamTimeout)
}

func NewVideoClientWithTimeout(profile string, log *zap.Logger, streamTimeout time.Duration) *VideoClient {
	if log == nil {
		log = zap.NewNop()
	}

	c := client.NewClient(profile,
		client.WithTimeout(streamTimeout),
		client.WithRetry(0),
	)

	return &VideoClient{
		httpClient:    c,
		logger:        log.Sugar(),
		streamTimeout: streamTimeout,
	}
}

func (vc *VideoClient) Close() {
	if vc.httpClient != nil {
		vc.httpClient.Close()
	}
}

func (vc *VideoClient) doRequest(
	ctx context.Context,
	method string,
	rawURL string,
	timeout time.Duration,
) (*client.Response, context.CancelFunc, error) {

	parsed, err := validateURL(rawURL)
	if err != nil {
		return nil, nil, err
	}

	return vc.doRequestWithReferer(ctx, method, rawURL, baseReferer(parsed), nil, timeout)
}

// doRequestWithReferer sama seperti doRequest, tetapi Referer dan header
// tambahan bisa diatur pemanggil. Referer kosong berarti header tidak dikirim.
func (vc *VideoClient) doRequestWithReferer(
	ctx context.Context,
	method string,
	rawURL string,
	referer string,
	headers map[string][]string,
	timeout time.Duration,
) (*client.Response, context.CancelFunc, error) {

	if _, err := validateURL(rawURL); err != nil {
		return nil, nil, err
	}

	var (
		reqCtx context.Context
		cancel context.CancelFunc
	)

	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		reqCtx, cancel = context.WithCancel(ctx)
	}

	resp, err := vc.httpClient.Do(reqCtx, &client.Request{
		Method:    method,
		URL:       rawURL,
		Headers:   headers,
		Referer:   referer,
		FetchMode: client.FetchModeNoCors,
	})

	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("%s %q failed: %w", method, rawURL, err)
	}

	if !resp.IsSuccess() {
		cancel()
		_ = resp.Body.Close()
		return nil, nil, fmt.Errorf("unexpected status %d for %q", resp.StatusCode, rawURL)
	}

	return resp, cancel, nil
}

func (vc *VideoClient) GetVideoStream(ctx context.Context, videoURL string) (io.ReadCloser, int64, error) {
	resp, cancel, err := vc.doRequest(ctx, http.MethodGet, videoURL, vc.streamTimeout)
	if err != nil {
		vc.logger.Errorw("video stream failed", "url", videoURL, "error", err)
		return nil, 0, err
	}

	cl := parseContentLength(resp)

	if cl == -1 {
		vc.logger.Infow("Content-Length not provided", "url", videoURL)
	} else {
		vc.logger.Debugw("Content-Length", "bytes", cl, "url", videoURL)
	}

	return &contextBody{
		ReadCloser: resp.Body,
		cancel:     cancel,
	}, cl, nil
}

func (vc *VideoClient) GetAudioStream(ctx context.Context, audioURL string) (io.ReadCloser, int64, error) {
	return vc.GetVideoStream(ctx, audioURL)
}

// thumbnailMaxBytes membatasi body thumbnail supaya CDN yang salah kirim
// file besar tidak menghabiskan memori.
const thumbnailMaxBytes = 20 << 20

// thumbnailAccept hanya meminta format yang bisa di-decode Go (JPEG/PNG/
// WebP/GIF). Tanpa Accept eksplisit CDN bisa membalas AVIF/HEIC yang tidak
// punya decoder, sehingga thumbnail gagal diproses dan video tampil hitam.
var thumbnailAccept = map[string][]string{
	"Accept": []string{"image/jpeg,image/png,image/webp,image/gif,*/*;q=0.8"},
}

func (vc *VideoClient) GetThumbnail(ctx context.Context, imageURL string) ([]byte, error) {
	data, err := vc.fetchThumbnail(ctx, imageURL, true)
	if err == nil {
		return data, nil
	}

	// Hanya ulangi untuk 4xx (kasus hotlink). Timeout/5xx tidak akan
	// membaik dengan menghapus Referer dan hanya menambah waktu tunggu.
	if !strings.Contains(err.Error(), "unexpected status 4") {
		vc.logger.Errorw("thumbnail fetch failed", "url", imageURL, "error", err)
		return nil, err
	}

	vc.logger.Warnw("thumbnail fetch with referer failed, retry without referer",
		"url", imageURL, "error", err)

	// Sebagian CDN menolak hotlink karena Referer yang dikirim adalah origin
	// CDN itu sendiri. Percobaan kedua tanpa Referer sering berhasil.
	data, retryErr := vc.fetchThumbnail(ctx, imageURL, false)
	if retryErr != nil {
		vc.logger.Errorw("thumbnail fetch failed", "url", imageURL, "error", retryErr)
		return nil, retryErr
	}

	return data, nil
}

func (vc *VideoClient) fetchThumbnail(ctx context.Context, imageURL string, withReferer bool) ([]byte, error) {
	referer := ""
	if withReferer {
		parsed, err := validateURL(imageURL)
		if err != nil {
			return nil, err
		}
		referer = baseReferer(parsed)
	}

	resp, cancel, err := vc.doRequestWithReferer(
		ctx, http.MethodGet, imageURL, referer, thumbnailAccept, defaultHeadTimeout,
	)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, thumbnailMaxBytes))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("thumbnail kosong: %q", imageURL)
	}

	vc.logger.Debugw("thumbnail fetched", "url", imageURL, "bytes", len(data))
	return data, nil
}

func (vc *VideoClient) GetContentType(ctx context.Context, rawURL string) (string, error) {
	resp, cancel, err := vc.doRequest(ctx, http.MethodHead, rawURL, defaultHeadTimeout)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer func() { _ = resp.Body.Close() }()

	ctype := resp.GetHeader("Content-Type")
	if ctype == "" {
		return "application/octet-stream", nil
	}

	return strings.Split(ctype, ";")[0], nil
}

var (
	clientPool []*VideoClient
	poolOnce   sync.Once
)

var browserPresets = []string{
	"chrome-144-windows", "chrome-144-macos",
	"chrome-143-windows", "chrome-143-macos",
	"safari-18", "firefox-133",
	"chrome-144-linux", "chrome-143-linux",
	"ios-chrome-144", "ios-chrome-143",
	"ios-safari-18", "ios-safari-17",
	"android-chrome-144", "android-chrome-143",
	"chrome-144", "chrome-143", "chrome-141", "chrome-133",
}

func initClientPool() {
	clientPool = make([]*VideoClient, len(browserPresets))
	for i, preset := range browserPresets {
		clientPool[i] = NewVideoClient(preset, nil)
	}
}

func getRotatedClient() *VideoClient {
	poolOnce.Do(initClientPool)
	randomIndex := rand.Intn(len(clientPool))
	return clientPool[randomIndex]
}

func GetVideoStream(ctx context.Context, url string) (io.ReadCloser, int64, error) {
	return getRotatedClient().GetVideoStream(ctx, url)
}

func GetAudioStream(ctx context.Context, url string) (io.ReadCloser, int64, error) {
	return getRotatedClient().GetAudioStream(ctx, url)
}

func GetThumbnail(ctx context.Context, url string) ([]byte, error) {
	return getRotatedClient().GetThumbnail(ctx, url)
}

func GetContentType(ctx context.Context, url string) (string, error) {
	return getRotatedClient().GetContentType(ctx, url)
}

func (vc *VideoClient) GetVideoStreamWithHeader(ctx context.Context, videoURL string) (io.ReadCloser, int64, string, error) {
	resp, cancel, err := vc.doRequest(ctx, http.MethodGet, videoURL, vc.streamTimeout)
	if err != nil {
		vc.logger.Errorw("video stream failed", "url", videoURL, "error", err)
		return nil, 0, "", err
	}

	cl := parseContentLength(resp)
	contentType := resp.GetHeader("Content-Type")

	if cl == -1 {
		vc.logger.Infow("Content-Length not provided", "url", videoURL)
	} else {
		vc.logger.Debugw("Content-Length", "bytes", cl, "url", videoURL)
	}

	return &contextBody{
		ReadCloser: resp.Body,
		cancel:     cancel,
	}, cl, contentType, nil
}

func GetVideoStreamWithHeader(ctx context.Context, url string) (io.ReadCloser, int64, string, error) {
	return getRotatedClient().GetVideoStreamWithHeader(ctx, url)
}
