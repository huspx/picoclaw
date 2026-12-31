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
	workspace  string
	maxBytes   int64
	sources    map[string]string
	snapshots  map[string][]byte
	registered map[string][]byte
	bytes      int64
	pixels     int64
	root       *os.Root
	dirs       []string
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

func (r *turnInlineImages) withOutput(ctx context.Context) context.Context {
	if len(r.snapshots) >= inlineImageLimit || r.openRoot() != nil {
		return ctx
	}
	if err := r.root.Mkdir(media.WorkspaceDirName, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return ctx
	}
	info, err := r.root.Lstat(media.WorkspaceDirName)
	if err != nil || !info.IsDir() {
		return ctx
	}
	dir := filepath.Join(media.WorkspaceDirName, "inline-"+rand.Text())
	if err := r.root.Mkdir(dir, 0o700); err != nil {
		return ctx
	}
	r.dirs = append(r.dirs, dir)
	abs := filepath.Join(r.workspace, dir)
	return toolshared.WithInlineOutput(ctx, abs, func(path string) {
		if ctx.Err() == nil && filepath.Dir(path) == abs {
			r.record(path, "")
		}
	})
}

func (r *turnInlineImages) recordMedia(store media.MediaStore, tool string, refs, inbound []string) {
	if store == nil {
		return
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref, "media://") || r.sources[ref] != "" || slices.Contains(inbound, ref) {
			continue
		}
		path, meta, err := store.ResolveWithMeta(ref)
		if err != nil || meta.CleanupPolicy == media.CleanupPolicyForgetOnly ||
			(meta.Source != "tool:"+tool && meta.Source != "tool:inline:"+tool) {
			continue
		}
		r.record(path, ref)
	}
}

func (r *turnInlineImages) record(path, ref string) {
	if len(r.snapshots) >= inlineImageLimit || r.bytes >= inlineByteLimit || !filepath.IsAbs(path) {
		return
	}
	rel, err := filepath.Rel(r.workspace, path)
	if err != nil || !filepath.IsLocal(rel) || r.openRoot() != nil {
		return
	}
	info, err := r.root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 ||
		info.Size() > min(r.maxBytes, inlineByteLimit-r.bytes) {
		return
	}
	file, err := r.root.Open(rel)
	if err != nil {
		return
	}
	defer file.Close()
	if current, statErr := file.Stat(); statErr != nil || !os.SameFile(info, current) {
		return
	}
	data := make([]byte, info.Size())
	if _, err = io.ReadFull(file, data); err != nil {
		return
	}
	dims, err := media.InspectImageBytes(data)
	if err != nil || (dims.Format != "png" && dims.Format != "jpeg") ||
		media.ValidateImageDimensions(
			dims,
			media.MaxImagePixels,
		) != nil || dims.Pixels+r.pixels > media.MaxTotalImagePixels ||
		(dims.Format == "png" && animatedInlinePNG(data)) {
		return
	}
	// DecodeConfig alone accepts truncated files. Validate pixels only after
	// enforcing byte and dimension bounds, then retain just the original bytes.
	if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
		return
	}
	id := "img" + rand.Text()
	r.snapshots[id] = data
	r.sources[rel] = id
	if ref != "" {
		r.sources[ref] = id
	}
	r.bytes += info.Size()
	r.pixels += dims.Pixels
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
