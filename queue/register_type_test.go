package queue

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type typedListJob struct {
	PostID int64 `json:"post_id"`
}

func (j *typedListJob) Handle() error { return nil }

type pinnedTypedJob struct{}

func (j *pinnedTypedJob) Handle() error   { return nil }
func (j *pinnedTypedJob) JobName() string { return "pinned.typed" }

func TestRegisterJobTypeRoundTripsAPayload(t *testing.T) {
	RegisterJobType(&typedListJob{})

	name, body, err := marshalJob(&typedListJob{PostID: 42})
	require.NoError(t, err)
	assert.Equal(t, "github.com/genesysflow/go-genesys/queue.typedListJob", name,
		"an unpinned job is stored under its type's name")

	job, gotName, err := unmarshalJob(context.Background(), body)
	require.NoError(t, err)
	assert.Equal(t, name, gotName)
	require.IsType(t, &typedListJob{}, job)
	assert.Equal(t, int64(42), job.(*typedListJob).PostID)
}

func TestRegisterJobTypeKeepsAPinnedName(t *testing.T) {
	RegisterJobType(&pinnedTypedJob{})

	name, _, err := marshalJob(&pinnedTypedJob{})
	require.NoError(t, err)
	assert.Equal(t, "pinned.typed", name)

	job, _, err := unmarshalJob(context.Background(), []byte(`{"job":"pinned.typed","data":{}}`))
	require.NoError(t, err)
	assert.IsType(t, &pinnedTypedJob{}, job)
}

func TestRegisterJobTypeRefusesNil(t *testing.T) {
	assert.Panics(t, func() { RegisterJobType(nil) })
}

type valueReceiverJob struct {
	Count int `json:"count"`
}

func (j valueReceiverJob) Handle() error { return nil }

// A job registered as a value is still decoded into a pointer: a value
// cannot be decoded into.
func TestRegisterJobTypeDecodesAValueJob(t *testing.T) {
	RegisterJobType(valueReceiverJob{})

	name, body, err := marshalJob(valueReceiverJob{Count: 3})
	require.NoError(t, err)

	job, gotName, err := unmarshalJob(context.Background(), body)
	require.NoError(t, err)
	assert.Equal(t, name, gotName)
	require.IsType(t, &valueReceiverJob{}, job)
	assert.Equal(t, 3, job.(*valueReceiverJob).Count)
}
