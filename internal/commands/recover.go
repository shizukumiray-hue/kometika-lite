package commands

import (
	"context"

	"go.uber.org/zap"
)

// safeGo menjalankan fn di goroutine terpisah dengan pemulihan panic.
// Panic di goroutine mana pun tanpa recover akan mematikan seluruh proses,
// jadi semua goroutine yang di-spawn manual wajib lewat sini (atau memakai
// defer recoverGoroutine langsung di badan goroutine).
func safeGo(name string, fn func()) {
	go func() {
		defer recoverGoroutine(name)
		fn()
	}()
}

// safeGoCtx seperti safeGo tetapi menerima context yang dapat dibatalkan.
// fn akan segera berhenti jika ctx selesai (misal saat shutdown bot).
func safeGoCtx(name string, ctx context.Context, fn func(ctx context.Context)) {
	go func() {
		defer recoverGoroutine(name)
		fn(ctx)
	}()
}

// recoverGoroutine memulihkan panic di goroutine, mencatatnya, dan mencegah
// proses mati. Dipanggil via defer di awal goroutine.
func recoverGoroutine(name string) {
	if r := recover(); r != nil {
		zap.L().Error("Panic di goroutine "+name,
			zap.Any("recover", r),
			zap.Stack("stack"),
		)
	}
}
