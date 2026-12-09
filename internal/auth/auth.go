package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/argon2"
)

// argon2id parameters (OWASP-recommended range, sized for a Raspberry Pi).
const (
	argonTime    = 3
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
	hashParts    = 6 // "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
)

const (
	totpPeriod     = 30
	totpDigits     = 6
	lockoutBase    = time.Minute
	lockoutMax     = 15 * time.Minute
	lockoutDoubles = 4 // 1m, 2m, 4m, 8m, then capped at 15m
	limiterPruneAt = 1024
	failureMemory  = 24 * time.Hour
	trustFor       = 30 * 24 * time.Hour
	sessionIDBytes = 32
)

// Hasher runs argon2 one at a time so parallel login attempts can't exhaust a Pi's RAM.
type Hasher struct {
	mu sync.Mutex
}

func (hash *Hasher) Hash(password string) string {
	salt := make([]byte, argonSaltLen)
	_, _ = rand.Read(salt) // never fails since Go 1.24

	hash.mu.Lock()
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	hash.mu.Unlock()

	b64 := base64.RawStdEncoding

	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

func (hash *Hasher) Verify(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != hashParts || parts[1] != "argon2id" {
		return false
	}

	var memory, iterations uint32

	var threads uint8

	_, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads)
	if err != nil {
		return false
	}

	b64 := base64.RawStdEncoding
	salt, saltErr := b64.DecodeString(parts[4])
	want, keyErr := b64.DecodeString(parts[5])

	if saltErr != nil || keyErr != nil || len(want) != argonKeyLen {
		return false
	}

	hash.mu.Lock()
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, argonKeyLen)
	hash.mu.Unlock()

	return subtle.ConstantTimeCompare(got, want) == 1
}

func totpOptions() totp.ValidateOpts {
	return totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
}

// CheckTOTP accepts the code for the current 30s step or one step either side,
// but never a step at or before lastStep, so a code can't be replayed.
// It returns the matched step, to be stored as the new lastStep.
func CheckTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	if len(code) != totpDigits {
		return 0, false
	}

	for _, offset := range []int64{0, -1, 1} {
		step := now.Unix()/totpPeriod + offset
		if step <= lastStep {
			continue
		}

		want, err := totp.GenerateCodeCustom(secret, time.Unix(step*totpPeriod, 0), totpOptions())
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step, true
		}
	}

	return 0, false
}

// Limiter locks a key (client IP, or "*" for all clients) after repeated failures,
// doubling the lockout from 1 minute up to 15 minutes. It also remembers the keys
// that signed in recently, so the caller can spare them the "*" lockout.
type Limiter struct {
	mu      sync.Mutex
	m       map[string]*failures
	trusted map[string]time.Time // key → last successful sign-in
}

type failures struct {
	count int
	last  time.Time
	until time.Time
}

func NewLimiter() *Limiter {
	return &Limiter{m: map[string]*failures{}, trusted: map[string]time.Time{}}
}

func (lim *Limiter) Wait(key string, now time.Time) time.Duration {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	if entry := lim.m[key]; entry != nil && now.Before(entry.until) {
		return entry.until.Sub(now)
	}

	return 0
}

// Attempt counts an attempt against every key in limits (key → threshold) before it is
// checked, under one lock, so concurrent attempts can't all slip past the threshold.
// If any key is locked it returns how long to wait and counts nothing.
// A successful attempt should be followed by Reset.
func (lim *Limiter) Attempt(limits map[string]int, now time.Time) time.Duration {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	var wait time.Duration

	for key := range limits {
		if entry := lim.m[key]; entry != nil && now.Before(entry.until) {
			wait = max(wait, entry.until.Sub(now))
		}
	}

	if wait > 0 {
		return wait
	}

	for key, threshold := range limits {
		lim.record(key, threshold, now)
	}

	return 0
}

// Trust records that key signed in successfully at now.
// ponytail: never pruned; only the admin's own addresses get here.
func (lim *Limiter) Trust(key string, now time.Time) {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	lim.trusted[key] = now
}

// Trusted reports whether key signed in successfully within the last 30 days.
func (lim *Limiter) Trusted(key string, now time.Time) bool {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	last, found := lim.trusted[key]

	return found && now.Sub(last) <= trustFor
}

func (lim *Limiter) Fail(key string, threshold int, now time.Time) {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	lim.record(key, threshold, now)
}

func (lim *Limiter) Reset(key string) {
	lim.mu.Lock()
	defer lim.mu.Unlock()

	delete(lim.m, key)
}

// record counts a failure for key; lim.mu must be held.
func (lim *Limiter) record(key string, threshold int, now time.Time) {
	if len(lim.m) > limiterPruneAt {
		for other, entry := range lim.m {
			if now.Sub(entry.last) > failureMemory {
				delete(lim.m, other)
			}
		}
	}

	entry := lim.m[key]
	if entry == nil || now.Sub(entry.last) > failureMemory {
		entry = &failures{}
		lim.m[key] = entry
	}

	entry.count++
	entry.last = now

	if entry.count >= threshold {
		entry.until = now.Add(min(lockoutBase<<min(entry.count-threshold, lockoutDoubles), lockoutMax))
	}
}

const (
	SessionCookie = "__Host-session"
	sessionMaxAge = 12 * time.Hour
	// SessionIdleMax is how long a session lasts without a request.
	SessionIdleMax = 30 * time.Minute
)

// Sessions are kept in memory only; a restart logs everyone out.
type Sessions struct {
	mu    sync.Mutex
	m     map[string]session
	epoch uint64 // bumped by Clear
}

type session struct{ created, seen time.Time }

func NewSessions() *Sessions {
	return &Sessions{m: map[string]session{}}
}

func (store *Sessions) Create(now time.Time) string {
	store.mu.Lock()
	defer store.mu.Unlock()

	return store.add(now)
}

// Epoch changes on every Clear. Read it before checking credentials and pass it to
// CreateSince, so a Clear in between (a password change) refuses the session.
func (store *Sessions) Epoch() uint64 {
	store.mu.Lock()
	defer store.mu.Unlock()

	return store.epoch
}

// CreateSince creates a session only if Clear hasn't run since epoch was read.
func (store *Sessions) CreateSince(now time.Time, epoch uint64) (string, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()

	if store.epoch != epoch {
		return "", false
	}

	return store.add(now), true
}

func (store *Sessions) Valid(sessionID string, now time.Time) bool {
	store.mu.Lock()
	defer store.mu.Unlock()

	sess, found := store.m[sessionID]
	if !found {
		return false
	}

	if sess.expired(now) {
		delete(store.m, sessionID)
		return false
	}

	sess.seen = now
	store.m[sessionID] = sess

	return true
}

func (store *Sessions) Delete(sessionID string) {
	store.mu.Lock()
	defer store.mu.Unlock()

	delete(store.m, sessionID)
}

func (store *Sessions) Clear() {
	store.mu.Lock()
	defer store.mu.Unlock()

	store.epoch++
	clear(store.m)
}

// add creates a session and drops expired ones; store.mu must be held.
func (store *Sessions) add(now time.Time) string {
	buf := make([]byte, sessionIDBytes)
	_, _ = rand.Read(buf) // never fails since Go 1.24
	sessionID := base64.RawURLEncoding.EncodeToString(buf)

	for other, sess := range store.m {
		if sess.expired(now) {
			delete(store.m, other)
		}
	}

	store.m[sessionID] = session{created: now, seen: now}

	return sessionID
}

func (sess session) expired(now time.Time) bool {
	return now.Sub(sess.created) > sessionMaxAge || now.Sub(sess.seen) > SessionIdleMax
}
