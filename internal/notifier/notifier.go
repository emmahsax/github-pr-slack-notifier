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
// grouped into threads. The Format* methods let each implementation
// render in its own destination's markup (Slack mrkdwn, Discord's
// markdown subset, plain text, etc.) — callers never construct
// formatted/marked-up text themselves, only pass the underlying content
// through these methods and send whatever string comes back.
type Notifier interface {
	// Send delivers text. threadTS, if non-empty, posts text as a reply
	// within that existing thread — implementations that don't support
	// threading ignore it.
	Send(ctx context.Context, text, threadTS string) (Result, error)
	// Update edits a previously sent message's text in place. ts is the
	// target message's own handle, as returned in Result.ThreadTS.
	// Implementations that don't support editing return an error.
	Update(ctx context.Context, ts, text string) error

	// FormatHeader renders the message identifying a PR — used both as a
	// thread's root message and as the first line of a flat (non-threaded)
	// message — with authorLogin called out and linked to htmlURL.
	FormatHeader(htmlURL, owner, repo string, number int, authorLogin, title string) string
	// FormatAction renders one notification's "@sender verb[: detail]"
	// line. When url is non-empty, verb is rendered as a link to it.
	FormatAction(senderLogin, verb, url, detail string) string
	// FormatFlatMessage combines an already-formatted header and action
	// line into the single message a non-threading delivery sends (the
	// action set off from the header, e.g. as a quoted line underneath).
	FormatFlatMessage(header, actionLine string) string
}
