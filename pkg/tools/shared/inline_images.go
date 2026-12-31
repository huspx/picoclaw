package toolshared

import "context"

type (
	inlineImagesKey struct{}
	inlineOutputKey struct{}
)

type inlineOutput struct {
	dir    string
	record func(string)
}

// WithInlineImages binds the current turn's inline image registration callback.
func WithInlineImages(ctx context.Context, fn func(context.Context, []string) ([]string, error)) context.Context {
	if fn == nil && InlineImages(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, inlineImagesKey{}, fn)
}

// InlineImages returns the current turn's registration callback, if available.
func InlineImages(ctx context.Context) func(context.Context, []string) ([]string, error) {
	fn, _ := ctx.Value(inlineImagesKey{}).(func(context.Context, []string) ([]string, error))
	return fn
}

// WithInlineOutput binds an exec invocation's private output directory and recorder.
func WithInlineOutput(ctx context.Context, dir string, record func(path string)) context.Context {
	if dir == "" && record == nil && ctx.Value(inlineOutputKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, inlineOutputKey{}, inlineOutput{dir: dir, record: record})
}

// InlineOutput returns the host-provided directory and recorder, if available.
func InlineOutput(ctx context.Context) (string, func(string)) {
	output, _ := ctx.Value(inlineOutputKey{}).(inlineOutput)
	return output.dir, output.record
}
