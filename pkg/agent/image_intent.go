package agent

import (
	"regexp"
	"strings"

	"github.com/sipeed/picoclaw/pkg/providers"
)

var (
	imageReplyPositivePattern = regexp.MustCompile(
		`(?i)(?:发|来|给|找|搜|整)(?:我)?(?:个|张|一张|几张|点|些)?[^，。！？,.!?]{0,12}(?:图片|照片|相片|表情包|表情|图|照)|` +
			`(?:想看|要看|看看)[^，。！？,.!?]{0,12}(?:图片|照片|相片|表情包|图)|` +
			`(?:图片|照片|表情包)[^，。！？,.!?]{0,6}(?:发|给)我|` +
			`(?:send|show|find|give)\s+(?:me\s+)?(?:a|an|some)?\s*(?:pictures?|images?|photos?|pics?|stickers?|memes?)`,
	)
	imageGeneratePositivePattern = regexp.MustCompile(
		`(?i)(?:画|绘制|创作|生成|做)(?:我)?(?:一|1|个|张|只|幅|副|两|2|三|3|四|4|点|些)[^，。！？,.!?]{1,20}|` +
			`(?:画|绘制|创作|生成)(?:我)?[^，。！？,.!?]{0,12}(?:图|画|照片|壁纸|海报|插画|头像|表情包|场景|猫|狗|人|风景)|` +
			`(?:设计)(?:一|1|个|张|幅|副)?[^，。！？,.!?]{0,12}(?:图|画|照片|壁纸|海报|插画|头像|表情包|场景)|` +
			`(?:帮我|给我|为我)(?:画|生成|制作|绘制)|` +
			`(?:generate|create|draw|paint|render)\s+(?:me\s+)?(?:a|an|some|1|one)?\s*[^，。！？,.!?]{0,30}(?:image|picture|photo|illustration|poster|wallpaper|drawing)|` +
			`(?:generate|create|draw|paint|render)\s+(?:me\s+)?(?:a|an|some)\s+[^，。！？,.!?]{1,30}`,
	)
	imageGenerateNegativePattern = regexp.MustCompile(
		`(?i)(?:不要|不用|不需要|别|无需|不想)(?:再|给我|帮我)?(?:生成|画|绘制|创作|制作)?(?:个|张|一张|点|些)?(?:图片|照片|相片|插画|海报|壁纸|图)|` +
			`(?:不要|不用|别|不需要|无需)(?:帮我|给我)?(?:改图|修改|编辑|重绘|图生图|改这张图|修改这张图|编辑这张图)|` +
			`(?:no|don't|do not)\s+(?:generate|draw|create|paint).{0,16}(?:images?|pictures?|photos?|drawings?)|` +
			`(?:no|don't|do not)\s+(?:edit|modify|change|retouch|redraw).{0,16}(?:images?|pictures?|photos?|drawings?)`,
	)
	imageEditPositivePattern = regexp.MustCompile(
		`(?i)(?:把|将)(?:这|那)?(?:张|个|幅|副)?(?:图|图片|照片|相片|画)[^，。！？,.!?]{0,24}(?:改|修改|编辑|变成|换成|替换|重绘|生成)|` +
			`(?:编辑|修改|改图|修图|重绘|图生图|基于这张图|参考这张图|以这张图为参考)|` +
			`(?:edit|modify|change|retouch|redraw|inpaint|image-to-image)\s+(?:this\s+|the\s+)?(?:image|picture|photo|pic|drawing|background)`,
	)
	imageSearchPositivePattern = regexp.MustCompile(
		`(?i)(?:以图搜图|搜同款|找同款|搜相似图|找相似图|搜一下这张图|搜这张图|找这张图|` +
			`search\s+by\s+(?:this\s+|the\s+)?image|reverse\s+image\s+search)`,
	)
	imageReplyNegativePattern = regexp.MustCompile(
		`(?i)(?:不要|不用|不需要|别|无需|不想)(?:再|给我|帮我)?(?:发|来|给|整)?(?:个|张|一张|点|些)?(?:图片|照片|相片|表情包|表情|图|照)|` +
			`(?:描述|分析|识别).{0,8}(?:图片|照片|相片|图)|` +
			`(?:no|don't|do not)\s+(?:send|want).{0,12}(?:images?|pictures?|photos?|stickers?|memes?)`,
	)
)

var imageReplyPositivePhrases = []string{
	"发个图",
	"发张图",
	"发一张图",
	"发点图",
	"发几张图",
	"发图片",
	"发张图片",
	"发个图片",
	"发一张图片",
	"来张图",
	"来张图片",
	"来一张图",
	"来一张图片",
	"来点图",
	"发张照片",
	"发个照片",
	"发照片",
	"来张照片",
	"来张相片",
	"来张照",
	"来张风景照",
	"来张自拍",
	"发张相片",
	"找张图",
	"找张图片",
	"找个图",
	"找图片",
	"搜张图",
	"搜个图",
	"搜图片",
	"图片发我",
	"图发我",
	"发我一张图",
	"发我张图",
	"给我发张图",
	"给我来张图",
	"发个表情包",
	"发张表情包",
	"发一个表情包",
	"发点表情包",
	"发表情包",
	"来个表情包",
	"来张表情包",
	"来点表情包",
	"来表情包",
	"发个表情",
	"来个表情",
	"整点表情包",
	"斗图",
	"send me a picture",
	"send a picture",
	"send me an image",
	"send an image",
	"send me a photo",
	"send a photo",
	"send me a pic",
	"send a pic",
	"send me a sticker",
	"send a sticker",
	"send me a meme",
	"send a meme",
	"show me a picture",
	"show me an image",
	"find me a picture",
	"find an image",
	"picture please",
	"image please",
	"sticker please",
	"meme please",
}

var imageReplyNegativePhrases = []string{
	"不要图片",
	"不用图片",
	"不需要图片",
	"别发图片",
	"不要发图片",
	"不用发图片",
	"别发图",
	"不要发图",
	"不用发图",
	"不要照片",
	"不用照片",
	"别发照片",
	"不要表情包",
	"不用表情包",
	"别发表情包",
	"不发表情包",
	"不要表情",
	"不用表情",
	"文字回复",
	"用文字",
	"打字回复",
	"描述图片",
	"描述一下图",
	"分析图片",
	"识别图片",
	"看看这张图",
	"这张图",
	"图片里",
	"图里有什么",
	"能发图片吗",
	"可以发图片吗",
	"会不会发图片",
	"能发表情包吗",
	"no image",
	"no picture",
	"don't send an image",
	"do not send an image",
	"don't send a picture",
	"do not send a picture",
	"text reply",
	"describe the image",
	"analyze the image",
	"what is in the image",
}

// imageSearchRequested reports whether the current message asks to search by
// an existing image. It runs before generic negative phrases so messages such
// as "搜一下这张图" are not mistaken for image-analysis requests.
func imageSearchRequested(text string) bool {
	for _, phrase := range []string{
		"不要以图搜图",
		"别以图搜图",
		"不用以图搜图",
		"不需要以图搜图",
		"不要搜同款",
		"别搜同款",
	} {
		if strings.Contains(text, phrase) {
			return false
		}
	}
	return imageSearchPositivePattern.MatchString(text)
}

// imageEditRequested reports whether the message explicitly asks to edit or
// retouch an existing image. Explicit negative instructions win so phrases such
// as "不要编辑这张图" are not treated as generation requests. It runs before
// generic negative phrases (such as "这张图") so genuine edit requests are not
// mistaken for image-analysis requests.
func imageEditRequested(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return false
	}
	for _, phrase := range []string{
		"不要改图",
		"别改图",
		"不用改图",
		"不需要改图",
		"不要编辑",
		"别编辑",
		"不用编辑",
		"不需要编辑",
		"不要修图",
		"别修图",
		"不要重绘",
		"别重绘",
		"don't edit",
		"do not edit",
		"don't modify",
		"do not modify",
		"don't retouch",
		"do not retouch",
	} {
		if strings.Contains(text, phrase) {
			return false
		}
	}
	return imageEditPositivePattern.MatchString(text)
}

// imageReplyRequested reports whether the current user message explicitly asks
// for an image or sticker. Negative instructions win over request phrases.
func imageReplyRequested(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return false
	}
	if imageSearchRequested(text) {
		return true
	}
	for _, phrase := range imageReplyNegativePhrases {
		if strings.Contains(text, phrase) {
			return false
		}
	}
	if imageReplyNegativePattern.MatchString(text) {
		return false
	}
	for _, phrase := range imageReplyPositivePhrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return imageReplyPositivePattern.MatchString(text)
}

func imageReplyPromptPart() PromptPart {
	return PromptPart{
		ID:    "instruction.image_reply",
		Layer: PromptLayerInstruction,
		Slot:  PromptSlotOutput,
		Source: PromptSource{
			ID:   PromptSourceImageReply,
			Name: "image.reply",
		},
		Title: "Image reply requested",
		Content: "The user's current message asks for an image, sticker, or image search. " +
			"If the message includes an image path tag such as [image:/path] and asks to find the same, similar, or source image (以图搜图/搜同款), " +
			"call `send_image` with that path in `image`; `query` may add a short description. " +
			"Otherwise call `send_image` with a short, concrete `query` describing the subject or mood, " +
			"and set `kind` to \"sticker\" for 表情包, meme, or sticker requests. " +
			"The tool searches or uses the image and downloads the result before sending it. " +
			"The image is the reply: do not call `send_file` and do not send a separate text reply. " +
			"If `send_image` fails, explain briefly in text instead.",
		Stable: false,
		Cache:  PromptCacheNone,
	}
}

func imageReplyOverlays(agent *AgentInstance, message string) []PromptPart {
	if imageGenerationRequested(message) && agentHasTool(agent, "generate_image") {
		return []PromptPart{imageGeneratePromptPart()}
	}
	if !agentHasTool(agent, "send_image") || !imageReplyRequested(message) {
		return nil
	}
	return []PromptPart{imageReplyPromptPart()}
}

func toolCallsIncludeImageReply(toolCalls []providers.ToolCall) bool {
	for _, toolCall := range toolCalls {
		name := strings.TrimSpace(toolCall.Name)
		if strings.EqualFold(name, "send_image") || strings.EqualFold(name, "generate_image") {
			return true
		}
	}
	return false
}

// imageGenerationRequested reports whether the user explicitly asks for a new
// image to be created (draw/paint/generate) rather than an existing image to be
// searched and sent. Negative instructions win.
func imageGenerationRequested(message string) bool {
	text := strings.ToLower(strings.TrimSpace(message))
	if text == "" {
		return false
	}
	if imageEditRequested(text) {
		return true
	}
	for _, phrase := range imageReplyNegativePhrases {
		if strings.Contains(text, phrase) {
			// A "don't send an image" phrase still allows explicit generation
			// only when generation verbs are present. Conservative: treat as
			// negative.
			return false
		}
	}
	if imageReplyNegativePattern.MatchString(text) || imageGenerateNegativePattern.MatchString(text) {
		return false
	}
	return imageGeneratePositivePattern.MatchString(text) || imageEditPositivePattern.MatchString(text)
}

func imageGeneratePromptPart() PromptPart {
	return PromptPart{
		ID:    "instruction.image_generate",
		Layer: PromptLayerInstruction,
		Slot:  PromptSlotOutput,
		Source: PromptSource{
			ID:   PromptSourceImageReply,
			Name: "image.generate",
		},
		Title: "Image generation requested",
		Content: "The user asked you to create or edit an image. " +
			"Call the `generate_image` tool with a concrete `prompt` describing the subject, style and composition. " +
			"When the user asks to modify, retouch, or edit an existing image and its reference is available " +
			"(for example an image path tag such as [image:/path] or media:// reference in the current message), " +
			"pass that reference in the `image` parameter so the tool performs image-to-image editing. " +
			"Map requested shapes to `aspect_ratio` (default 1:1) and image count to `count` (1-4). " +
			"The generated image is the reply: do not call `send_file` and do not send a separate text reply. " +
			"If `generate_image` fails, explain briefly in text instead.",
		Stable: false,
		Cache:  PromptCacheNone,
	}
}
