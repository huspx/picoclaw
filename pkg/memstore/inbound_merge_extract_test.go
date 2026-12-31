package memstore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestInboundMergeExtractionSegmentReference(t *testing.T) {
	store := newTestStore(t)
	parent := "first source\n以后叫我小舟\nlast source"
	segment := "以后叫我小舟"
	start := strings.Index(parent, segment)
	source := ExtractSource{EventID: "event-two", SessionKey: "session", MessageID: "two", Role: "user"}
	if _, err := store.EnqueueExtractionSegmentJob(
		context.Background(),
		source,
		parent,
		start,
		start+len(segment),
	); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ListJobs(context.Background(), JobPending, 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs=%v err=%v", jobs, err)
	}
	if strings.Contains(jobs[0].Payload, segment) || strings.Contains(jobs[0].Payload, parent) {
		t.Fatal("job contains source plaintext")
	}
	var payload ExtractionJobPayload
	if err := json.Unmarshal([]byte(jobs[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.MessageID != "two" || store.ExtractionSourceFromMessage(payload, parent) != segment {
		t.Fatalf("incorrect source selection: %#v", payload)
	}
	if store.ExtractionSourceFromMessage(payload, "x"+parent) != "" ||
		store.ExtractionSourceFromMessage(payload, parent+"x") != "" {
		t.Fatal("modified parent was accepted")
	}
	payload.SourceEnd++
	if store.ExtractionSourceFromMessage(payload, parent) != "" {
		t.Fatal("modified source range was accepted")
	}
}
