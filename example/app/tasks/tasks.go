// Package tasks holds the example application's scheduled work.
package tasks

import (
	"time"

	"github.com/genesysflow/go-genesys/example/app/jobs"
	"github.com/genesysflow/go-genesys/example/app/models"
	"github.com/genesysflow/go-genesys/facades/queue"
)

// staleAfter is how long a draft may sit untouched before it is pruned.
const staleAfter = 180 * 24 * time.Hour

// PruneStaleDrafts soft-deletes drafts nobody has touched in months.
// Soft, not hard: an author who comes back should find their work, not a
// hole where it was.
func PruneStaleDrafts() error {
	cutoff := time.Now().Add(-staleAfter)

	_, err := models.Posts.Query().
		WhereNull(models.Posts.PublishedAt).
		Where(models.Posts.UpdatedAt, "<", cutoff).
		Delete()

	return err
}

// QueueWeeklyDigest pushes the digest job onto the queue, so the
// scheduler process hands the work off rather than doing it itself.
func QueueWeeklyDigest() error {
	return queue.Dispatch(&jobs.WeeklyDigest{Since: time.Now().Add(-7 * 24 * time.Hour)})
}
