package web

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCheckUpdatesRetries(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()

		var checkedAt []time.Duration // since start; the clock is fake, so these are exact

		web := &Web{version: "dev", latestRelease: func(context.Context, string) (string, error) {
			checkedAt = append(checkedAt, time.Since(start))
			if len(checkedAt) <= 2 {
				return "", errors.New("network is unreachable") // the Pi booted before the network
			}

			return "v9.0.0", nil
		}}

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})

		go func() {
			web.CheckUpdates(ctx)
			close(done)
		}()

		time.Sleep(2*updateRetryEvery + updateCheckEvery + time.Minute)
		cancel()
		<-done

		assert.Equal(t, []time.Duration{
			0, updateRetryEvery, 2 * updateRetryEvery, // failures retry soon
			2*updateRetryEvery + updateCheckEvery, // a success waits a day
		}, checkedAt)
		assert.Equal(t, "v9.0.0", web.latest.Load())
	})
}
