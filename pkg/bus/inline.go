package bus

import "context"

// InlinePart is one ordered part of a final answer. An empty ID denotes
// Markdown. Images share immutable turn-local bytes by ID. Missing bytes
// mean the caption should be shown with an unavailable notice.
type InlinePart struct {
	Markdown string
	ID       string
	Caption  string
	Data     []byte
}

// InlineStreamer reports the actual delivery surface selected for this turn.
// FinalizeInline consumes the stream just like Finalize.
type InlineStreamer interface {
	SupportsInlineImages() bool
	FinalizeInline(ctx context.Context, parts []InlinePart) error
}
