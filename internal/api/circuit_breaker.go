package api

import (
	"math/rand/v2"
	"sync"
	"time"
)

// State adalah kondisi circuit breaker untuk satu endpoint API.
type State int

const (
	StateClosed   State = iota // normal, request diizinkan
	StateOpen                  // tripped, request diblokir sampai cooldown habis
	StateHalfOpen              // masa uji, hanya beberapa request percobaan
)

// String membuat log menampilkan "open"/"half-open", bukan angka mentah.
// Sebelumnya log menulis `state: 2` karena State dicetak sebagai int.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// apiEntry menyimpan statistik satu API.
type apiEntry struct {
	state State

	consecFail   int // kegagalan berturut-turut (direset saat sukses)
	totalFail    int // total kegagalan sejak proses start
	totalSuccess int // total keberhasilan sejak proses start

	lastFailAt    time.Time
	lastSuccessAt time.Time
	lastError     string

	openedAt    time.Time // kapan breaker masuk Open
	cooldownEnd time.Time // kapan boleh dicoba lagi

	trialInFlight  int       // jumlah request percobaan yang sedang berjalan
	trialGrantedAt time.Time // kapan trial terakhir diberikan
}

// Stats adalah snapshot diagnostik satu API.
type Stats struct {
	State               State
	ConsecutiveFailures int
	TotalFailures       int
	TotalSuccess        int
	LastError           string
	LastFailAt          time.Time
	LastSuccessAt       time.Time
	CooldownEnds        time.Time
}

// CircuitBreaker mengelola kesehatan banyak API sekaligus, dipisah per nama API.
//
// Perbaikan dibanding versi sebelumnya:
//  1. Half-open dulu mengizinkan SEMUA goroutine lewat begitu cooldown habis
//     (thundering herd: 200 worker menabrak API yang baru pulih, langsung
//     kena blokir lagi). Sekarang hanya `halfOpenMax` request percobaan
//     (default 1) yang boleh berjalan; sisanya di-skip.
//  2. Slot trial yang menggantung (handler panic atau lupa memanggil
//     RecordSuccess/RecordFailure) dilepas otomatis setelah `trialTimeout`
//     supaya API tidak terkunci selamanya.
//  3. Cooldown diberi jitter ±20% agar beberapa API yang jatuh bersamaan
//     tidak pulih dan ditabrak serentak.
//  4. Statistik lengkap (sukses/gagal total, error terakhir) + Prune().
//
// Semua method aman dipanggil dari banyak goroutine.
type CircuitBreaker struct {
	mu      sync.Mutex
	entries map[string]*apiEntry

	threshold    int           // jumlah gagal berturut-turut sebelum Open
	cooldown     time.Duration // lama masa blokir
	halfOpenMax  int           // maksimal request percobaan saat half-open
	trialTimeout time.Duration
	jitter       float64 // 0.2 = ±20%

	now func() time.Time
}

// NewCircuitBreaker membuat circuit breaker baru.
//
// Contoh:
//
//	cb := NewCircuitBreaker(3, 5*time.Minute) // 3 gagal berturut-turut → blokir 5 menit
func NewCircuitBreaker(threshold int, cooldown time.Duration) *CircuitBreaker {
	if threshold < 1 {
		threshold = 1
	}
	if cooldown <= 0 {
		cooldown = time.Minute
	}
	return &CircuitBreaker{
		entries:      make(map[string]*apiEntry),
		threshold:    threshold,
		cooldown:     cooldown,
		halfOpenMax:  1,
		trialTimeout: 2 * time.Minute,
		jitter:       0.2,
		now:          time.Now,
	}
}

// WithHalfOpenMax mengatur berapa request percobaan yang boleh berjalan
// bersamaan saat half-open. Nilai < 1 akan dianggap 1.
func (cb *CircuitBreaker) WithHalfOpenMax(n int) *CircuitBreaker {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if n < 1 {
		n = 1
	}
	cb.halfOpenMax = n
	return cb
}

// WithJitter mengatur besar jitter cooldown (0 = tanpa jitter, 0.2 = ±20%).
func (cb *CircuitBreaker) WithJitter(j float64) *CircuitBreaker {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if j < 0 {
		j = 0
	}
	if j > 0.5 {
		j = 0.5
	}
	cb.jitter = j
	return cb
}

// entryLocked mengambil (atau membuat) entry. Pemanggil wajib memegang lock.
func (cb *CircuitBreaker) entryLocked(name string) *apiEntry {
	e, ok := cb.entries[name]
	if !ok {
		e = &apiEntry{state: StateClosed}
		cb.entries[name] = e
	}
	return e
}

// jitteredCooldown mengembalikan cooldown dengan jitter acak.
// Pemanggil wajib memegang lock (hanya membaca field konfigurasi).
func (cb *CircuitBreaker) jitteredCooldown() time.Duration {
	if cb.jitter <= 0 {
		return cb.cooldown
	}
	factor := 1 + (rand.Float64()*2-1)*cb.jitter
	if factor < 0.1 {
		factor = 0.1
	}
	return time.Duration(float64(cb.cooldown) * factor)
}

// CanAttempt melaporkan apakah API boleh dicoba sekarang.
//
// Return false hanya jika breaker Open dan masih cooldown, atau sedang
// half-open tetapi kuota request percobaan sudah terpakai.
func (cb *CircuitBreaker) CanAttempt(name string) bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e := cb.entryLocked(name)
	now := cb.now()

	switch e.state {
	case StateOpen:
		if now.Before(e.cooldownEnd) {
			return false
		}
		// Cooldown selesai → masuk masa uji.
		e.state = StateHalfOpen
		e.trialInFlight = 0
		e.trialGrantedAt = time.Time{}

	case StateHalfOpen:
		// Lepas slot trial yang menggantung agar API tidak terkunci.
		if e.trialInFlight > 0 && cb.trialTimeout > 0 &&
			!e.trialGrantedAt.IsZero() && now.Sub(e.trialGrantedAt) > cb.trialTimeout {
			e.trialInFlight = 0
		}
	}

	if e.state != StateHalfOpen {
		return true
	}

	if e.trialInFlight >= cb.halfOpenMax {
		return false
	}
	e.trialInFlight++
	e.trialGrantedAt = now
	return true
}

// RecordSuccess menandai API berhasil: breaker ditutup dan counter direset.
func (cb *CircuitBreaker) RecordSuccess(name string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e := cb.entryLocked(name)
	now := cb.now()

	if e.state == StateHalfOpen && e.trialInFlight > 0 {
		e.trialInFlight--
	}

	e.state = StateClosed
	e.consecFail = 0
	e.totalSuccess++
	e.lastSuccessAt = now
	e.lastError = ""
	e.openedAt = time.Time{}
	e.cooldownEnd = time.Time{}
}

// RecordFailure menandai API gagal (tanpa detail error).
func (cb *CircuitBreaker) RecordFailure(name string) {
	cb.RecordFailureWithError(name, nil)
}

// RecordFailureWithError menandai API gagal sekaligus menyimpan pesan error
// terakhir untuk ditampilkan di /status atau log.
func (cb *CircuitBreaker) RecordFailureWithError(name string, err error) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e := cb.entryLocked(name)
	now := cb.now()

	if e.state == StateHalfOpen && e.trialInFlight > 0 {
		e.trialInFlight--
	}

	e.consecFail++
	e.totalFail++
	e.lastFailAt = now
	if err != nil {
		e.lastError = err.Error()
	}

	trip := false
	switch e.state {
	case StateHalfOpen:
		// Trial gagal → API dianggap masih sakit.
		trip = true
	case StateClosed:
		trip = e.consecFail >= cb.threshold
	}

	if trip {
		e.state = StateOpen
		e.openedAt = now
		e.cooldownEnd = now.Add(cb.jitteredCooldown())
		e.trialInFlight = 0
	}
}

// Release mengembalikan slot trial half-open tanpa mengubah state.
// Berguna untuk pola `defer cb.Release(name)` saat handler punya banyak
// jalur return yang tidak selalu memanggil RecordSuccess/RecordFailure.
//
// Catatan: caller di paket facebook/instagram/tiktok belum memakainya karena
// semua jalur return-nya sudah berakhir di RecordSuccess/RecordFailure. Kalau
// nanti ada jalur return baru, tambahkan `defer cb.Release(name)` setelah
// CanAttempt bernilai true supaya slot trial tidak menggantung.
func (cb *CircuitBreaker) Release(name string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e, ok := cb.entries[name]
	if !ok {
		return
	}
	if e.state == StateHalfOpen && e.trialInFlight > 0 {
		e.trialInFlight--
	}
}

// Reset mengembalikan satu API ke kondisi normal.
func (cb *CircuitBreaker) Reset(name string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if e, ok := cb.entries[name]; ok {
		*e = apiEntry{state: StateClosed}
	}
}

// ResetAll mengembalikan seluruh API ke kondisi normal.
func (cb *CircuitBreaker) ResetAll() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	for _, e := range cb.entries {
		*e = apiEntry{state: StateClosed}
	}
}

// GetStatus mengembalikan ringkasan satu API.
// failures = jumlah gagal berturut-turut, cooldownEndsAt hanya terisi saat Open.
func (cb *CircuitBreaker) GetStatus(name string) (failures int, state State, cooldownEndsAt time.Time) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e := cb.entryLocked(name)
	failures = e.consecFail
	state = e.state
	if e.state == StateOpen {
		cooldownEndsAt = e.cooldownEnd
	}
	return
}

// Stats mengembalikan snapshot lengkap satu API.
func (cb *CircuitBreaker) Stats(name string) Stats {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	e := cb.entryLocked(name)
	s := Stats{
		State:               e.state,
		ConsecutiveFailures: e.consecFail,
		TotalFailures:       e.totalFail,
		TotalSuccess:        e.totalSuccess,
		LastError:           e.lastError,
		LastFailAt:          e.lastFailAt,
		LastSuccessAt:       e.lastSuccessAt,
	}
	if e.state == StateOpen {
		s.CooldownEnds = e.cooldownEnd
	}
	return s
}

// Snapshot mengembalikan status semua API yang pernah dicoba.
func (cb *CircuitBreaker) Snapshot() map[string]Stats {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	out := make(map[string]Stats, len(cb.entries))
	for name, e := range cb.entries {
		s := Stats{
			State:               e.state,
			ConsecutiveFailures: e.consecFail,
			TotalFailures:       e.totalFail,
			TotalSuccess:        e.totalSuccess,
			LastError:           e.lastError,
			LastFailAt:          e.lastFailAt,
			LastSuccessAt:       e.lastSuccessAt,
		}
		if e.state == StateOpen {
			s.CooldownEnds = e.cooldownEnd
		}
		out[name] = s
	}
	return out
}

// Prune membuang entry yang sudah lama tidak dipakai (tidak ada aktivitas
// sukses/gagal lebih dari maxIdle dan sedang Closed). Return jumlah entry
// yang dibuang.
func (cb *CircuitBreaker) Prune(maxIdle time.Duration) int {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if maxIdle <= 0 {
		return 0
	}
	now := cb.now()
	removed := 0

	for name, e := range cb.entries {
		if e.state != StateClosed {
			continue
		}
		last := e.lastSuccessAt
		if e.lastFailAt.After(last) {
			last = e.lastFailAt
		}
		if last.IsZero() {
			continue
		}
		if now.Sub(last) > maxIdle {
			delete(cb.entries, name)
			removed++
		}
	}
	return removed
}
