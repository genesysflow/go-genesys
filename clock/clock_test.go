package clock_test

import (
	"testing"
	"time"

	"github.com/genesysflow/go-genesys/cache"
	"github.com/genesysflow/go-genesys/clock"
	"github.com/genesysflow/go-genesys/queue"
	"github.com/genesysflow/go-genesys/urlsign"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFreezeStopsTheClockUntilTheTestEnds(t *testing.T) {
	at := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	t.Run("frozen", func(t *testing.T) {
		now := clock.Freeze(t, at)
		assert.Equal(t, at, clock.Now())
		now.Travel(90 * time.Minute)
		assert.Equal(t, at.Add(90*time.Minute), clock.Now())
		assert.Equal(t, 90*time.Minute, clock.Since(at))
		now.TravelTo(at)
		assert.Equal(t, at, clock.Now())
	})
	assert.WithinDuration(t, time.Now(), clock.Now(), time.Minute, "the real clock is back")
}

// The framework's own deadlines follow the frozen clock.
func TestFrameworkDeadlinesFollowTheClock(t *testing.T) {
	now := clock.Freeze(t)

	store := cache.NewMemoryStore()
	require.NoError(t, store.Put("greeting", "hello", time.Hour))

	signer := urlsign.New([]byte("0123456789abcdef0123456789abcdef"))
	link, err := signer.SignTemporary("https://example.test/download", time.Hour)
	require.NoError(t, err)

	jobs := queue.NewMemoryQueue()
	require.NoError(t, jobs.Later(time.Hour, &tickJob{}))

	now.Travel(59 * time.Minute)
	has, err := store.Has("greeting")
	require.NoError(t, err)
	assert.True(t, has)
	assert.True(t, signer.Verify(link))
	reserved, err := jobs.Pop("")
	require.NoError(t, err)
	assert.Nil(t, reserved, "not due yet")

	now.Travel(2 * time.Minute)
	has, err = store.Has("greeting")
	require.NoError(t, err)
	assert.False(t, has, "expired")
	assert.False(t, signer.Verify(link), "expired")
	reserved, err = jobs.Pop("")
	require.NoError(t, err)
	assert.NotNil(t, reserved, "due")
}

type tickJob struct{}

func (tickJob) Handle() error { return nil }
