package auth

import (
	"encoding/base64"
	"strconv"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/argon2"
)

const hashTestPassword = "correct horse battery staple"

func TestHasherHash(t *testing.T) {
	t.Parallel()

	hash := &Hasher{}
	encoded := hash.Hash(hashTestPassword)

	assert.True(t, hash.Verify(hashTestPassword, encoded))
	assert.NotEqual(t, encoded, hash.Hash(hashTestPassword), "hashes must be salted")
}

func TestHasherVerify(t *testing.T) {
	t.Parallel()

	hash := &Hasher{}
	encoded := hash.Hash(hashTestPassword)

	tests := []struct {
		name     string
		password string
		encoded  string
		want     bool
	}{
		{
			name:     "correct_password",
			password: hashTestPassword,
			encoded:  encoded,
			want:     true,
		},
		{
			name:     "wrong_password",
			password: hashTestPassword + "!",
			encoded:  encoded,
			want:     false,
		},
		{
			name:     "empty_password",
			password: "",
			encoded:  encoded,
			want:     false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, test.want, hash.Verify(test.password, test.encoded))
		})
	}
}

func TestHasherVerifyMalformed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		encoded string
	}{
		{
			name:    "not_a_hash",
			encoded: "not-a-hash",
		},
		{
			name:    "wrong_algorithm",
			encoded: "$argon2i$v=19$m=65536,t=3,p=2$c2FsdA$a2V5",
		},
		{
			name:    "bad_params",
			encoded: "$argon2id$v=19$m=x,t=3,p=2$c2FsdA$a2V5",
		},
		{
			name:    "bad_base64",
			encoded: "$argon2id$v=19$m=65536,t=3,p=2$!!$a2V5",
		},
		{
			name:    "short_key",
			encoded: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$a2V5",
		},
		{
			name:    "bad_salt_with_key_for_empty_salt",
			encoded: "$argon2id$v=19$m=8,t=1,p=1$!!$" + emptySaltKey(t),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.False(t, (&Hasher{}).Verify(hashTestPassword, test.encoded))
		})
	}
}

func TestCheckTOTP(t *testing.T) {
	t.Parallel()

	secret, now := totpFixture(t)
	step := now.Unix() / totpPeriod

	tests := []struct {
		name     string
		at       time.Duration // code generated at now+at
		lastStep int64
		wantStep int64
	}{
		{
			name:     "current_code",
			wantStep: step,
		},
		{
			name:     "previous_step",
			at:       -totpPeriod * time.Second,
			wantStep: step - 1,
		},
		{
			name:     "next_step",
			at:       totpPeriod * time.Second,
			wantStep: step + 1,
		},
		{
			name:     "next_step_after_use",
			at:       totpPeriod * time.Second,
			lastStep: step,
			wantStep: step + 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			gotStep, valid := CheckTOTP(secret, mustCode(t, secret, now.Add(test.at)), now, test.lastStep)
			require.True(t, valid)
			assert.Equal(t, test.wantStep, gotStep)
		})
	}
}

func TestCheckTOTPRejected(t *testing.T) {
	t.Parallel()

	secret, now := totpFixture(t)

	tests := []struct {
		name     string
		code     string
		lastStep int64
	}{
		{
			name:     "replayed_code",
			code:     mustCode(t, secret, now),
			lastStep: now.Unix() / totpPeriod,
		},
		{
			name: "expired_code",
			code: mustCode(t, secret, now.Add(-5*time.Minute)),
		},
		{
			name: "wrong_length",
			code: "12345",
		},
		{
			name: "empty_code",
			code: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			gotStep, valid := CheckTOTP(secret, test.code, now, test.lastStep)
			assert.False(t, valid)
			assert.Zero(t, gotStep)
		})
	}
}

func TestLimiter(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name     string
		failures int
		reset    bool
		wantWait time.Duration
	}{
		{
			name:     "below_threshold",
			failures: 4,
			wantWait: 0,
		},
		{
			name:     "at_threshold",
			failures: 5,
			wantWait: time.Minute,
		},
		{
			name:     "doubles",
			failures: 7,
			wantWait: 4 * time.Minute,
		},
		{
			name:     "capped",
			failures: 20,
			wantWait: 15 * time.Minute,
		},
		{
			name:     "reset_unlocks",
			failures: 20,
			reset:    true,
			wantWait: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			lim := NewLimiter()
			for range test.failures {
				lim.Fail("10.0.0.1", 5, now)
			}

			if test.reset {
				lim.Reset("10.0.0.1")
			}

			assert.Equal(t, test.wantWait, lim.Wait("10.0.0.1", now))
			assert.Zero(t, lim.Wait("10.0.0.2", now), "other keys must not be locked")
		})
	}
}

func TestLimiterForgetsOldFailures(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name     string
		later    time.Duration
		wantWait time.Duration
	}{
		{
			name:     "within_memory",
			later:    failureMemory,
			wantWait: 2 * time.Minute, // the 6th failure in a row
		},
		{
			name:     "after_memory",
			later:    failureMemory + time.Second,
			wantWait: 0, // counting starts again at 1
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			lim := NewLimiter()
			for range 5 {
				lim.Fail("10.0.0.1", 5, now)
			}

			lim.Fail("10.0.0.1", 5, now.Add(test.later))
			assert.Equal(t, test.wantWait, lim.Wait("10.0.0.1", now.Add(test.later)))
		})
	}
}

func TestLimiterPrunesStaleClients(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name     string
		clients  int
		later    time.Duration
		wantSize int
	}{
		{
			name:     "at_prune_limit",
			clients:  limiterPruneAt,
			later:    failureMemory + time.Second,
			wantSize: limiterPruneAt + 1,
		},
		{
			name:     "over_prune_limit",
			clients:  limiterPruneAt + 1,
			later:    failureMemory + time.Second,
			wantSize: 1,
		},
		{
			name:     "over_limit_but_not_stale",
			clients:  limiterPruneAt + 1,
			later:    failureMemory,
			wantSize: limiterPruneAt + 2,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			lim := NewLimiter()
			for client := range test.clients {
				lim.Fail(strconv.Itoa(client), 5, now)
			}

			lim.Fail("new", 5, now.Add(test.later))

			lim.mu.Lock()
			defer lim.mu.Unlock()

			assert.Len(t, lim.m, test.wantSize, "stale clients are dropped once more than limiterPruneAt are tracked")
		})
	}
}

func TestLimiterAttempt(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)
	limits := map[string]int{"10.0.0.1": 5, "*": 20}

	tests := []struct {
		name           string
		ipFailures     int
		globalFailures int
		attempts       int           // Attempt calls before the one checked
		checkAt        time.Duration // after now
		wantWait       time.Duration
	}{
		{
			name:     "unlocked",
			wantWait: 0,
		},
		{
			name:     "counts_each_attempt",
			attempts: 5,
			wantWait: time.Minute,
		},
		{
			name:       "ip_locked",
			ipFailures: 5,
			wantWait:   time.Minute,
		},
		{
			name:       "last_nanosecond_of_lockout",
			ipFailures: 5,
			checkAt:    time.Minute - time.Nanosecond,
			wantWait:   time.Nanosecond,
		},
		{
			name:           "global_locked",
			globalFailures: 20,
			wantWait:       time.Minute,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			lim := NewLimiter()
			for range test.ipFailures {
				lim.Fail("10.0.0.1", 5, now)
			}

			for range test.globalFailures {
				lim.Fail("*", 20, now)
			}

			for range test.attempts {
				lim.Attempt(limits, now)
			}

			assert.Equal(t, test.wantWait, lim.Attempt(limits, now.Add(test.checkAt)))
		})
	}
}

// While one key is locked, attempts count against none of them: a locked-out client
// must not push the global counter, and a global lockout must not lock its clients.
func TestLimiterAttemptRefusedCountsNothing(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)
	limits := map[string]int{"10.0.0.1": 5, "*": 20}

	lim := NewLimiter()
	for range 4 {
		lim.Fail("10.0.0.1", 5, now)
	}

	for range 20 {
		lim.Fail("*", 20, now)
	}

	for range 10 {
		require.Positive(t, lim.Attempt(limits, now), "the global lockout refuses the attempt")
	}

	lim.Reset("*")
	assert.Zero(t, lim.Attempt(limits, now), "the client's fifth attempt is still allowed")
}

func TestLimiterTrusted(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name    string
		trusted bool
		checkAt time.Duration // after the sign-in
		want    bool
	}{
		{
			name: "never_signed_in",
			want: false,
		},
		{
			name:    "signed_in_recently",
			trusted: true,
			checkAt: time.Hour,
			want:    true,
		},
		{
			name:    "exactly_at_limit",
			trusted: true,
			checkAt: trustFor,
			want:    true,
		},
		{
			name:    "just_past_limit",
			trusted: true,
			checkAt: trustFor + time.Nanosecond,
			want:    false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			lim := NewLimiter()
			if test.trusted {
				lim.Trust("10.0.0.1", now)
			}

			assert.Equal(t, test.want, lim.Trusted("10.0.0.1", now.Add(test.checkAt)))
			assert.False(t, lim.Trusted("10.0.0.2", now.Add(test.checkAt)), "other keys must not be trusted")
		})
	}
}

func TestSessionsCreateSince(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name  string
		clear bool
		want  bool
	}{
		{
			name: "same_epoch",
			want: true,
		},
		{
			name:  "cleared_since",
			clear: true,
			want:  false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			sess := NewSessions()
			epoch := sess.Epoch()
			older := sess.Create(now)

			if test.clear {
				sess.Clear()
			}

			sessionID, created := sess.CreateSince(now, epoch)
			assert.Equal(t, test.want, created)
			assert.Equal(t, test.want, sess.Valid(sessionID, now), "only a created session is valid")
			assert.Equal(t, !test.clear, sess.Valid(older, now), "Clear signs out existing sessions")
		})
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name     string
		activity []time.Duration // offsets from creation at which the session is used before the check
		checkAt  time.Duration
		forged   bool
		want     bool
	}{
		{
			name:    "fresh",
			checkAt: time.Minute,
			want:    true,
		},
		{
			name:    "idle_timeout",
			checkAt: SessionIdleMax + time.Second,
			want:    false,
		},

		{
			name:     "kept_alive",
			activity: []time.Duration{20 * time.Minute, 40 * time.Minute},
			checkAt:  60 * time.Minute,
			want:     true,
		},
		{
			name:     "max_age",
			activity: everyTwentyMinutes(t, sessionMaxAge),
			checkAt:  sessionMaxAge + time.Minute,
			want:     false,
		},
		{
			name:    "forged_id",
			checkAt: time.Minute,
			forged:  true,
			want:    false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			sess := NewSessions()
			sessionID := sess.Create(now)

			for _, offset := range test.activity {
				sess.Valid(sessionID, now.Add(offset))
			}

			if test.forged {
				sessionID = "forged"
			}

			assert.Equal(t, test.want, sess.Valid(sessionID, now.Add(test.checkAt)))
		})
	}
}

func TestSessionExpiryBoundaries(t *testing.T) {
	t.Parallel()

	created := time.Unix(1_700_000_000, 0)

	tests := []struct {
		name        string
		seen        time.Duration // after created
		checkAt     time.Duration // after created
		wantExpired bool
	}{
		{
			name:    "idle_exactly_at_limit",
			checkAt: SessionIdleMax,
		},
		{
			name:        "idle_just_past_limit",
			checkAt:     SessionIdleMax + time.Nanosecond,
			wantExpired: true,
		},
		{
			name:    "age_exactly_at_limit",
			seen:    sessionMaxAge - time.Minute,
			checkAt: sessionMaxAge,
		},
		{
			name:        "age_just_past_limit",
			seen:        sessionMaxAge - time.Minute,
			checkAt:     sessionMaxAge + time.Nanosecond,
			wantExpired: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			sess := session{created: created, seen: created.Add(test.seen)}
			assert.Equal(t, test.wantExpired, sess.expired(created.Add(test.checkAt)))
		})
	}
}

func totpFixture(t *testing.T) (string, time.Time) {
	t.Helper()

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "test", AccountName: "admin"})
	require.NoError(t, err)

	return key.Secret(), time.Unix(1_700_000_000, 0)
}

func mustCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()

	code, err := totp.GenerateCodeCustom(secret, at, totpOptions())
	require.NoError(t, err)

	return code
}

// emptySaltKey is the base64 argon2id key of hashTestPassword with an empty salt and the cheapest parameters.
func emptySaltKey(t *testing.T) string {
	t.Helper()

	key := argon2.IDKey([]byte(hashTestPassword), []byte{}, 1, 8, 1, argonKeyLen)

	return base64.RawStdEncoding.EncodeToString(key)
}

func everyTwentyMinutes(t *testing.T, until time.Duration) []time.Duration {
	t.Helper()

	var out []time.Duration
	for offset := 20 * time.Minute; offset < until; offset += 20 * time.Minute {
		out = append(out, offset)
	}

	return out
}
