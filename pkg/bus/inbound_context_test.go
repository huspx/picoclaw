package bus

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestStreamTargetFreezesOnlyReplyRoute(t *testing.T) {
	in := InboundContext{
		Channel: "office", ChatID: "chat", ChatType: "group", MessageID: "anchor", Mentioned: true,
		ReplyToMessageID: "parent", ReplyReference: &ReplyReference{MessageID: "parent"},
		Raw:      map[string]string{"thread_id": "thread", "root_id": "root", "extra": "private"},
		Segments: []InboundSegment{{Content: "private"}},
	}
	ctx := WithStreamTarget(t.Context(), &in)
	in.Raw["thread_id"], in.Raw["root_id"] = "other", "other"
	got := StreamTarget(ctx)
	if got.ThreadID() != "thread" || got.Raw["root_id"] != "root" || got.MessageID != "anchor" ||
		got.ReplyToMessageID != "parent" || got.ChatType != "group" || !got.Mentioned {
		t.Fatalf("reply target changed after capture: %+v", got)
	}
	if got.ReplyReference != nil || len(got.Segments) != 0 || got.Raw["extra"] != "" {
		t.Fatal("stream retained inbound content")
	}
}

func TestReplyAttachmentReplayNeedsFreshResolution(t *testing.T) {
	msg := NormalizeInboundMessage(InboundMessage{Context: InboundContext{ReplyReference: &ReplyReference{
		MessageID: "source",
		Attachments: []ReplyAttachment{{
			Kind: " FILE ", Name: " list.txt ", Fetchable: true, ResourceRef: "reply://old",
			ResourceScope: "old-scope", ContentType: "text/plain", Size: 11, UnavailableReason: "timeout",
		}},
	}}})
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var restored InboundMessage
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	want := ReplyAttachment{Kind: "file", Name: "list.txt", Fetchable: true}
	r := restored.Context.ReplyReference
	if r == nil || r.MessageID != "source" || len(r.Attachments) != 1 || r.Attachments[0] != want {
		t.Fatalf("unexpected persisted reply: %+v", r)
	}
}

func TestNormalizeInboundMessagePreservesReplyReference(t *testing.T) {
	t.Parallel()

	input := InboundMessage{
		Context: InboundContext{
			Channel:  "qq",
			ChatID:   "chat-1",
			SenderID: "user-1",
			ReplyReference: &ReplyReference{
				MessageID:  "quote-1",
				AuthorName: " 李四 ",
				Content:    " quoted text ",
				Images:     []string{"media://quoted-image"},
				Attachments: []ReplyAttachment{
					{Kind: "FILE", Name: "../明细.xlsx"},
				},
			},
		},
	}

	got := NormalizeInboundMessage(input)
	ref := got.Context.ReplyReference
	if ref == nil {
		t.Fatal("ReplyReference was dropped")
	}
	if ref.MessageID != "quote-1" || ref.AuthorName != "李四" {
		t.Fatalf("reference = %#v", ref)
	}
	if !reflect.DeepEqual(ref.Images, []string{"media://quoted-image"}) {
		t.Fatalf("images = %#v", ref.Images)
	}
	if len(ref.Attachments) != 1 || ref.Attachments[0].Kind != "file" ||
		ref.Attachments[0].Name != "../明细.xlsx" {
		t.Fatalf("attachments = %#v", ref.Attachments)
	}
	if got.Context.Channel != "qq" || got.Context.ChatID != "chat-1" {
		t.Fatalf("context = %#v", got.Context)
	}
}
