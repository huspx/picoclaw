package toolshared

import "context"

type (
	inlineImagesKey  struct{}
	inlineOutputKey  struct{}
	inlineCaptureKey struct{}
)

// InlineOutput describes a single synchronous exec invocation.
type InlineOutput struct {
	Dir         string
	Record      func(path string) bool
	Unavailable string
}

// WithInlineCapture limits binary output collection to one synchronous call.
func WithInlineCapture(ctx context.Context, capture func(string, []byte)) context.Context {
	if capture == nil && InlineCapture(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, inlineCaptureKey{}, capture)
}

// InlineCapture accepts newly stored bytes, never a model-supplied path.
func InlineCapture(ctx context.Context) func(string, []byte) {
	capture, _ := ctx.Value(inlineCaptureKey{}).(func(string, []byte))
	return capture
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
func WithInlineOutput(ctx context.Context, output InlineOutput) context.Context {
	if output.Dir == "" && output.Unavailable == "" && ctx.Value(inlineOutputKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, inlineOutputKey{}, output)
}

// InlineOutputFromContext returns the current invocation's output policy.
func InlineOutputFromContext(ctx context.Context) InlineOutput {
	output, _ := ctx.Value(inlineOutputKey{}).(InlineOutput)
	return output
}
