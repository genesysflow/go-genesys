// Package listeners holds the example application's event listeners.
package listeners

import (
	"github.com/genesysflow/go-genesys/example/app/events"
	"github.com/genesysflow/go-genesys/example/app/jobs"
	"github.com/genesysflow/go-genesys/facades/queue"
)

// QueuePublishing hands a newly published post's follow-up work to a
// worker, rather than doing it in the request that published it.
//
// Registered in bootstrap/app.go:
//
//	events.Listen(dispatcher, listeners.QueuePublishing)
func QueuePublishing(published *events.PostPublished) error {
	return queue.Dispatch(&jobs.PublishPost{PostID: published.PostID})
}
