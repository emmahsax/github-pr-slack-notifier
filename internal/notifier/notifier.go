// Package notifier defines the provider-agnostic interface for delivering
// PR activity messages to a chat destination (Slack today; Discord/Teams
// are plausible future implementations).
package notifier

import "context"

// Result is what a delivery attempt returns. ThreadTS is an opaque handle
// to the message that was sent, usable as a future threadTS to reply into
// the same thread — populated only when the implementation supports
// threading.
type Result struct {
	ThreadTS string
}

// Notifier delivers text messages to a chat destination, optionally
// grouped into threads.
type Notifier interface {
	// Send delivers text. threadTS, if non-empty, posts text as a reply
	// within that existing thread — implementations that don't support
	// threading ignore it.
	Send(ctx context.Context, text, threadTS string) (Result, error)
	// Update edits a previously sent message's text in place. ts is the
	// target message's own handle, as returned in Result.ThreadTS.
	// Implementations that don't support editing return an error.
	Update(ctx context.Context, ts, text string) error
}
