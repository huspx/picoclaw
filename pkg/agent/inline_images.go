package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

const (
	inlineImageLimit = 5
	inlineByteLimit  = 20 << 20
	inlineFileLimit  = 10 << 20
)

// Only the turn's serial tool loop populates this table. Neither the model
// nor a Markdown destination can ask the host to open an arbitrary path.
type turnInlineImages struct {
	workspace   string
	maxBytes    int64
	sources     map[string]string
	snapshots   map[string][]byte
	registered  map[string][]byte
	bytes       int64
	pixels      int64
	root        *os.Root
	dirs        []string
	preparedDir string
}

func inlineImagesEnabled(cfg *config.Config, ts *turnState) bool {
	if cfg == nil || !cfg.Tools.Message.MediaEnabled || ts.depth != 0 ||
		!cfg.Tools.ToolAllowsChat("message", chatKindFromType(ts.opts.Dispatch.InboundContext)) ||
		!turnProfileToolAllowed(ts.profile, "message") || !agentHasTool(ts.agent, "message") ||
		channelTypeForTurn(cfg, ts.channel) != config.ChannelFeishu {
		return false
	}
	ch := cfg.Channels.Get(ts.channel)
	if ch == nil || !ch.Enabled {
		return false
	}
	decoded, err := ch.GetDecoded()
	settings, ok := decoded.(*config.FeishuSettings)
	return err == nil && ok && settings.InlineImages && settings.Streaming.Enabled &&
		settings.StepPushMode != "messages"
}

func newTurnInlineImages(workspace string, maxBytes int) *turnInlineImages {
	return &turnInlineImages{
		workspace: workspace, maxBytes: min(int64(maxBytes), inlineFileLimit),
		sources: make(map[string]string), snapshots: make(map[string][]byte), registered: make(map[string][]byte),
	}
}

func (r *turnInlineImages) close() {
	if r == nil || r.root == nil {
		return
	}
	for _, dir := range r.dirs {
		if err := r.root.RemoveAll(dir); err != nil {
			logger.WarnCF(
				"agent",
				"Failed to release inline output directory",
				map[string]any{"reason": "cleanup_failed"},
			)
		}
	}
	if err := r.root.Close(); err != nil {
		logger.WarnCF("agent", "Failed to close inline workspace", map[string]any{"reason": "close_failed"})
	}
}

func (r *turnInlineImages) openRoot() error {
	if r.root == nil {
		root, err := os.OpenRoot(r.workspace)
		if err != nil {
			return err
		}
		r.root = root
	}
	return nil
}

// Reserve the directory before advertising it. A second exec in the same
// model response gets its own directory and rechecks the remaining quota.
func (r *turnInlineImages) prepareOutput() (string, string) {
	if !r.acceptsSize(1) || r.pixels >= media.MaxTotalImagePixels {
		return "", "inline image quota exhausted for this turn; use existing charts only"
	}
	if r.preparedDir != "" {
		return r.preparedDir, ""
	}
	const unavailable = "cannot create the inline image output directory; use an explicit attachment instead"
	if r.openRoot() != nil {
		return "", unavailable
	}
	if err := r.root.Mkdir(media.WorkspaceDirName, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", unavailable
	}
	info, err := r.root.Lstat(media.WorkspaceDirName)
	if err != nil || !info.IsDir() {
		return "", unavailable
	}
	dir := filepath.Join(media.WorkspaceDirName, "inline-"+rand.Text())
	if err := r.root.Mkdir(dir, 0o700); err != nil {
		return "", unavailable
	}
	r.dirs = append(r.dirs, dir)
	r.preparedDir = filepath.Join(r.workspace, dir)
	return r.preparedDir, ""
}

func (r *turnInlineImages) withOutput(ctx context.Context) context.Context {
	dir, reason := r.prepareOutput()
	if reason != "" {
		return toolshared.WithInlineOutput(ctx, toolshared.InlineOutput{Unavailable: reason})
	}
	r.preparedDir = ""
	return toolshared.WithInlineOutput(ctx, toolshared.InlineOutput{Dir: dir, Record: func(path string) bool {
		return ctx.Err() == nil && filepath.Dir(path) == dir && r.record(path, "")
	}})
}

func (r *turnInlineImages) toolDefinitions(defs []providers.ToolDefinition) []providers.ToolDefinition {
	message, exec := -1, -1
	for i := range defs {
		switch defs[i].Function.Name {
		case "message":
			message = i
		case "exec":
			exec = i
		}
	}
	if message < 0 {
		return defs
	}
	// Registry definitions can be shared with non-streaming fallback calls.
	defs = slices.Clone(defs)
	defs[message].Function.Description += " For CardKit, use purpose=inline with media=[{\"path\":\"<returned path or media ref>\",\"type\":\"image\"}], no content or target, only for images reported as available this turn. This registers without sending. Place the returned Markdown markers in the final answer and edit only their captions. Never repeat sent attachments."
	if exec >= 0 {
		if _, reason := r.prepareOutput(); reason != "" {
			defs[exec].Function.Description += " Inline charts unavailable: " + reason + "."
		} else {
			defs[exec].Function.Description += " For charts in the final answer, use synchronous exec to write new static PNG or JPEG files directly to $PICOCLAW_INLINE_DIR. Register only the returned paths with message purpose=inline."
		}
	}
	return defs
}

// Keep only bytes supplied by the producer of a new ref during this call.
// No temporary media path is opened by the registration or rendering code.
type inlineCapture struct {
	images                  map[string]inlineImage
	remaining               int
	maxBytes, bytes, pixels int64
}

type inlineImage struct {
	data   []byte
	pixels int64
}

func (r *turnInlineImages) newCapture() inlineCapture {
	return inlineCapture{
		remaining: inlineImageLimit - len(r.snapshots),
		maxBytes:  r.maxBytes,
		bytes:     r.bytes,
		pixels:    r.pixels,
	}
}

func (c *inlineCapture) add(ref string, data []byte) {
	if len(c.images) >= c.remaining || len(data) == 0 || int64(len(data)) > min(c.maxBytes, inlineByteLimit-c.bytes) {
		return
	}
	img, ok := validateInlineImage(data, c.pixels)
	if !ok {
		return
	}
	if c.images == nil {
		c.images = make(map[string]inlineImage)
	}
	// The producer may reuse its buffer after the tool returns.
	img.data = bytes.Clone(data)
	c.images[ref] = img
	c.bytes += int64(len(data))
	c.pixels += img.pixels
}

func (r *turnInlineImages) recordMedia(
	store media.MediaStore,
	tool string,
	refs, inbound []string,
	captured inlineCapture,
) {
	if store == nil {
		return
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref, "media://") || r.sources[ref] != "" || slices.Contains(inbound, ref) {
			continue
		}
		path, meta, err := store.ResolveWithMeta(ref)
		if err != nil || meta.CleanupPolicy == media.CleanupPolicyForgetOnly {
			continue
		}
		if img, ok := captured.images[ref]; ok {
			r.snapshot(ref, img)
		} else if meta.Source == "tool:"+tool {
			r.record(path, ref)
		}
	}
}

func (r *turnInlineImages) acceptsSize(size int64) bool {
	return len(r.snapshots) < inlineImageLimit && size > 0 && size <= min(r.maxBytes, inlineByteLimit-r.bytes)
}

func (r *turnInlineImages) record(path, ref string) bool {
	if !filepath.IsAbs(path) || !r.acceptsSize(1) {
		return false
	}
	rel, err := filepath.Rel(r.workspace, path)
	if err != nil || !filepath.IsLocal(rel) || r.openRoot() != nil {
		return false
	}
	info, err := r.root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || !r.acceptsSize(info.Size()) {
		return false
	}
	file, err := r.root.Open(rel)
	if err != nil {
		return false
	}
	defer file.Close()
	if current, statErr := file.Stat(); statErr != nil || !os.SameFile(info, current) {
		return false
	}
	data := make([]byte, info.Size())
	if _, err = io.ReadFull(file, data); err != nil {
		return false
	}
	img, ok := validateInlineImage(data, r.pixels)
	if !ok || !r.snapshot(rel, img) {
		return false
	}
	if ref != "" {
		r.sources[ref] = r.sources[rel]
	}
	return true
}

func validateInlineImage(data []byte, usedPixels int64) (inlineImage, bool) {
	dims, err := media.InspectImageBytes(data)
	if err != nil || (dims.Format != "png" && dims.Format != "jpeg") ||
		media.ValidateImageDimensions(
			dims,
			media.MaxImagePixels,
		) != nil || dims.Pixels+usedPixels > media.MaxTotalImagePixels ||
		(dims.Format == "png" && animatedInlinePNG(data)) {
		return inlineImage{}, false
	}
	// DecodeConfig alone accepts truncated files. Validate pixels only after
	// enforcing byte and dimension bounds, then retain just the original bytes.
	if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
		return inlineImage{}, false
	}
	return inlineImage{data: data, pixels: dims.Pixels}, true
}

func (r *turnInlineImages) snapshot(source string, img inlineImage) bool {
	if !r.acceptsSize(int64(len(img.data))) || img.pixels+r.pixels > media.MaxTotalImagePixels {
		return false
	}
	id := "img" + rand.Text()
	r.snapshots[id] = img.data
	r.sources[source] = id
	r.bytes += int64(len(img.data))
	r.pixels += img.pixels
	return true
}

// In APNG the animation control chunk precedes the first IDAT chunk.
func animatedInlinePNG(data []byte) bool {
	for offset := 8; offset+12 <= len(data); {
		switch string(data[offset+4 : offset+8]) {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		size := binary.BigEndian.Uint32(data[offset:])
		if uint64(size) > uint64(len(data)-offset-12) {
			return false
		}
		offset += 12 + int(size)
	}
	return false
}

func (r *turnInlineImages) register(paths []string) ([]string, error) {
	if len(paths) == 0 || len(paths) > inlineImageLimit {
		return nil, errors.New("register one to five images")
	}
	ids := make([]string, len(paths))
	for i, path := range paths {
		if filepath.IsAbs(path) {
			rel, err := filepath.Rel(r.workspace, path)
			if err != nil {
				return nil, errors.New("image is outside the current workspace")
			}
			path = rel
		}
		ids[i] = r.sources[path]
		if ids[i] == "" {
			return nil, errors.New(
				"expected an eligible PNG or JPEG produced this turn; use an explicit attachment instead",
			)
		}
	}
	for i, id := range ids {
		r.registered[id] = r.snapshots[id]
		ids[i] = "![Image](pico-inline:" + id + ")"
	}
	return ids, nil
}

func (ts *turnState) withInlineTool(ctx context.Context, name string) context.Context {
	switch name {
	case "exec":
		return ts.inline.withOutput(ctx)
	case "message":
		return toolshared.WithInlineImages(ctx, func(call context.Context, paths []string) ([]string, error) {
			if err := call.Err(); err != nil {
				return nil, err
			}
			if turnStateFromContext(call) != ts || ts.hardAbortRequested() || tools.ToolAgentID(call) != ts.agentID ||
				tools.ToolSessionKey(
					call,
				) != ts.sessionKey || tools.ToolChannel(call) != ts.channel || tools.ToolChatID(call) != ts.chatID {
				return nil, errors.New("image registration does not target this turn")
			}
			return ts.inline.register(paths)
		})
	default:
		return ctx
	}
}

func inlineStream(stream bus.TurnProgress) bus.InlineStreamer {
	if s, ok := stream.(bus.InlineStreamer); ok && s.SupportsInlineImages() {
		return s
	}
	return nil
}
