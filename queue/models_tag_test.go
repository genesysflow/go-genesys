package queue_test

import (
	"testing"

	"github.com/genesysflow/go-genesys/queue"
	"github.com/stretchr/testify/assert"
)

// misspeltTag says queue:"modle": encoding/json put the whole model in
// the payload, and the worker ran on the copy taken at dispatch.
type misspeltTag struct {
	Post *queuedPost `json:"post" queue:"modle"`
}

func (misspeltTag) Handle() error { return nil }

type misspeltEnvelope struct {
	Post *queuedPost `json:"post" queue:"Model"`
}

type promotesMisspeltTag struct {
	misspeltEnvelope
}

func (promotesMisspeltTag) Handle() error { return nil }

// An unknown queue tag is refused when the job is registered - WithJobs,
// at boot - and, for a job never registered, when it is dispatched.
func TestModelFieldsRefuseAnUnknownQueueTag(t *testing.T) {
	assert.PanicsWithError(t, `queue: misspeltTag.Post has an unknown queue tag "modle" (the only one is queue:"model")`,
		func() { queue.RegisterJobType(&misspeltTag{}) })
	assert.PanicsWithError(t, `queue: promotesMisspeltTag.Post, inside the embedded misspeltEnvelope, has an unknown queue tag "Model" (the only one is queue:"model")`,
		func() { queue.RegisterJobType(&promotesMisspeltTag{}) })

	err := queue.NewMemoryQueue().Push(&misspeltTag{Post: &queuedPost{Title: "stale"}})
	assert.ErrorContains(t, err, `unknown queue tag "modle"`)
}
