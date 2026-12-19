package api

import (
	"errors"
	"testing"
	"time"
)

// newTestBreaker membuat breaker dengan waktu yang bisa dikendalikan tes.
// Jitter dimatikan supaya durasi cooldown deterministik.
func newTestBreaker(threshold int, cooldown time.Duration, now *time.Time) *CircuitBreaker {
	cb := NewCircuitBreaker(threshold, cooldown).WithJitter(0)
	cb.now = func() time.Time { return *now }
	return cb
}

func TestClosedTripSetelahAmbang(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(3, time.Minute, &now)
	const api = "TikTok/TikWM"

	for i := 0; i < 2; i++ {
		if !cb.CanAttempt(api) {
			t.Fatalf("percobaan ke-%d harus diizinkan saat state closed", i+1)
		}
		cb.RecordFailure(api)
	}

	if _, state, _ := cb.GetStatus(api); state != StateClosed {
		t.Fatalf("setelah 2 gagal state harus closed, dapat %v", state)
	}

	if !cb.CanAttempt(api) {
		t.Fatal("percobaan ketiga harus diizinkan")
	}
	cb.RecordFailure(api)

	failures, state, cooldownEnds := cb.GetStatus(api)
	if state != StateOpen {
		t.Fatalf("setelah 3 gagal state harus open, dapat %v", state)
	}
	if failures != 3 {
		t.Fatalf("consecutive failures harus 3, dapat %d", failures)
	}
	if cooldownEnds.IsZero() || !cooldownEnds.After(now) {
		t.Fatalf("cooldownEnds harus di masa depan, dapat %v", cooldownEnds)
	}
	if cb.CanAttempt(api) {
		t.Fatal("request harus diblokir selama cooldown")
	}
}

func TestSuccessMerisetCounter(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(3, time.Minute, &now)
	const api = "Instagram/FastDL"

	cb.CanAttempt(api)
	cb.RecordFailure(api)
	cb.CanAttempt(api)
	cb.RecordFailure(api)
	cb.CanAttempt(api)
	cb.RecordSuccess(api)

	stats := cb.Stats(api)
	if stats.State != StateClosed {
		t.Fatalf("state harus closed, dapat %v", stats.State)
	}
	if stats.ConsecutiveFailures != 0 {
		t.Fatalf("consecutive failures harus 0, dapat %d", stats.ConsecutiveFailures)
	}
	if stats.TotalFailures != 2 || stats.TotalSuccess != 1 {
		t.Fatalf("total harus 2 gagal / 1 sukses, dapat %d / %d", stats.TotalFailures, stats.TotalSuccess)
	}
}

func TestHalfOpenHanyaSatuTrial(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(1, time.Minute, &now)
	const api = "Facebook/Snapsave"

	cb.CanAttempt(api)
	cb.RecordFailure(api) // langsung trip karena threshold 1

	now = now.Add(2 * time.Minute) // cooldown 1 menit sudah lewat

	if !cb.CanAttempt(api) {
		t.Fatal("trial pertama saat half-open harus diizinkan")
	}
	if cb.CanAttempt(api) {
		t.Fatal("trial kedua harus ditolak karena halfOpenMax=1 (anti thundering herd)")
	}

	cb.RecordSuccess(api)
	if _, state, _ := cb.GetStatus(api); state != StateClosed {
		t.Fatalf("trial sukses harus menutup breaker, dapat %v", state)
	}
}

func TestHalfOpenGagalLangsungTripLagi(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(5, time.Minute, &now)
	const api = "TikTok/Ssstik"

	cb.CanAttempt(api)
	cb.RecordFailure(api)
	for i := 0; i < 4; i++ {
		cb.CanAttempt(api)
		cb.RecordFailure(api)
	}
	if _, state, _ := cb.GetStatus(api); state != StateOpen {
		t.Fatalf("harus open, dapat %v", state)
	}

	now = now.Add(90 * time.Second)
	if !cb.CanAttempt(api) {
		t.Fatal("trial harus diizinkan setelah cooldown")
	}
	// Threshold 5, tapi trial gagal saat half-open harus langsung trip lagi.
	cb.RecordFailure(api)
	if _, state, _ := cb.GetStatus(api); state != StateOpen {
		t.Fatalf("trial gagal harus langsung open, dapat %v", state)
	}
}

func TestHalfOpenTrialTimeoutMelepasSlot(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(1, time.Minute, &now)
	const api = "Facebook/FlyDev"

	cb.CanAttempt(api)
	cb.RecordFailure(api)

	now = now.Add(2 * time.Minute)
	if !cb.CanAttempt(api) {
		t.Fatal("trial pertama harus diizinkan")
	}
	// Handler panik / lupa memanggil Record*: slot harus dilepas otomatis.
	now = now.Add(3 * time.Minute) // > trialTimeout (2 menit)
	if !cb.CanAttempt(api) {
		t.Fatal("slot trial harus dilepas setelah trialTimeout")
	}
}

func TestLastErrorTersimpan(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(2, time.Minute, &now)
	const api = "MediaFire"

	cb.CanAttempt(api)
	cb.RecordFailureWithError(api, errors.New("502 bad gateway"))

	if got := cb.Stats(api).LastError; got != "502 bad gateway" {
		t.Fatalf("last error harus tersimpan, dapat %q", got)
	}

	cb.CanAttempt(api)
	cb.RecordSuccess(api)
	if got := cb.Stats(api).LastError; got != "" {
		t.Fatalf("last error harus dikosongkan saat sukses, dapat %q", got)
	}
}

func TestResetDanSnapshot(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(1, time.Minute, &now)

	cb.CanAttempt("A")
	cb.RecordFailure("A")
	cb.CanAttempt("B")
	cb.RecordSuccess("B")

	snap := cb.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("snapshot harus berisi 2 entry, dapat %d", len(snap))
	}
	if snap["A"].State != StateOpen {
		t.Fatalf("A harus open, dapat %v", snap["A"].State)
	}

	cb.Reset("A")
	if snap := cb.Snapshot(); snap["A"].State != StateClosed {
		t.Fatalf("A harus closed setelah Reset, dapat %v", snap["A"].State)
	}

	cb.CanAttempt("A")
	cb.RecordFailure("A")
	cb.ResetAll()
	for name, st := range cb.Snapshot() {
		if st.State != StateClosed {
			t.Fatalf("%s harus closed setelah ResetAll, dapat %v", name, st.State)
		}
	}
}

func TestStateString(t *testing.T) {
	cases := map[State]string{
		StateClosed:   "closed",
		StateOpen:     "open",
		StateHalfOpen: "half-open",
		State(99):     "unknown",
	}
	for state, want := range cases {
		if got := state.String(); got != want {
			t.Fatalf("State(%d).String() = %q, mau %q", int(state), got, want)
		}
	}
}

func TestPruneMembuangEntryIdle(t *testing.T) {
	now := time.Now()
	cb := newTestBreaker(1, time.Minute, &now)

	cb.CanAttempt("Lama")
	cb.RecordSuccess("Lama")

	now = now.Add(2 * time.Hour)
	cb.CanAttempt("Baru")
	cb.RecordSuccess("Baru")

	removed := cb.Prune(time.Hour)
	if removed != 1 {
		t.Fatalf("harus membuang 1 entry idle, dapat %d", removed)
	}
	if _, ok := cb.Snapshot()["Lama"]; ok {
		t.Fatal("entry Lama harus sudah dibuang")
	}
	if _, ok := cb.Snapshot()["Baru"]; !ok {
		t.Fatal("entry Baru tidak boleh dibuang")
	}
}
