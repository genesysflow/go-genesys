// Package events holds what the example application announces, for
// listeners to act on.
package events

// PostPublished is dispatched when a post goes live. It needs no Name()
// method: listeners subscribe to the type, and the compiler checks that
// what they receive is a PostPublished.
type PostPublished struct {
	PostID int64
	Title  string
}
