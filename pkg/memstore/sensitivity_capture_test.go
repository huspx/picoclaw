package memstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSensitivityCaptureHelpers(t *testing.T) {
	if got := NormalizeSensitivityCapture(""); got != SensitivityCaptureExplicitOnly {
		t.Fatalf("empty normalized = %q, want explicit_only", got)
	}
	if got := NormalizeSensitivityCapture("  OFF "); got != SensitivityCaptureOff {
		t.Fatalf("OFF normalized = %q, want off", got)
	}
	if got := NormalizeSensitivityCapture("On"); got != SensitivityCaptureOn {
		t.Fatalf("On normalized = %q, want on", got)
	}
	if got := NormalizeSensitivityCapture("invalid"); got != SensitivityCaptureExplicitOnly {
		t.Fatalf("invalid normalized = %q, want explicit_only", got)
	}

	for _, valid := range []string{"", "  ", "off", "OFF", "explicit_only", "on", " ON "} {
		if !IsValidSensitivityCapture(valid) {
			t.Errorf("IsValidSensitivityCapture(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"always", "all", "none", "true"} {
		if IsValidSensitivityCapture(invalid) {
			t.Errorf("IsValidSensitivityCapture(%q) = true, want false", invalid)
		}
	}
}

func TestPrepareAddInputAndCorrectEscalateSensitivity(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Empty sensitivity classifies from text.
	res, err := s.Add(ctx, AddInput{
		Text:  "我确诊了糖尿病",
		Layer: LayerProfile,
	})
	if err != nil {
		t.Fatalf("Add empty sensitivity: %v", err)
	}
	if res.Entry.Sensitivity != SensitivitySensitive {
		t.Fatalf("empty sensitivity got %q, want sensitive", res.Entry.Sensitivity)
	}

	// Explicit normal cannot downgrade sensitive text.
	res2, err := s.Add(ctx, AddInput{
		Text:        "我的家庭住址在西湖区",
		Layer:       LayerProfile,
		Sensitivity: SensitivityNormal,
	})
	if err != nil {
		t.Fatalf("Add normal with sensitive text: %v", err)
	}
	if res2.Entry.Sensitivity != SensitivitySensitive {
		t.Fatalf("normal sensitivity on sensitive text got %q, want sensitive", res2.Entry.Sensitivity)
	}

	// Explicit secret and secret text remain hard-rejected.
	if _, err := s.Add(ctx, AddInput{
		Text:        "普通文本",
		Layer:       LayerProfile,
		Sensitivity: SensitivitySecret,
	}); err == nil {
		t.Fatal("explicit secret sensitivity must be rejected")
	}
	if _, err := s.Add(ctx, AddInput{
		Text:  "我的私钥是 abc",
		Layer: LayerProfile,
	}); err == nil {
		t.Fatal("secret text must be rejected")
	}

	// Correct escalates a normal entry to sensitive when new text is sensitive.
	base, err := s.Add(ctx, AddInput{
		Text:  "我平时喜欢散步",
		Layer: LayerProfile,
	})
	if err != nil {
		t.Fatalf("Add base: %v", err)
	}
	if base.Entry.Sensitivity != SensitivityNormal {
		t.Fatalf("base sensitivity = %q, want normal", base.Entry.Sensitivity)
	}
	escalated, err := s.Correct(ctx, base.Entry.ID, AddInput{
		Text:        "我确诊了高血压需要散步",
		Sensitivity: SensitivityNormal,
	})
	if err != nil {
		t.Fatalf("Correct escalate: %v", err)
	}
	if escalated.Entry.Sensitivity != SensitivitySensitive {
		t.Fatalf("escalated sensitivity = %q, want sensitive", escalated.Entry.Sensitivity)
	}

	// Correct refuses to downgrade an existing sensitive entry back to normal.
	kept, err := s.Correct(ctx, escalated.Entry.ID, AddInput{
		Text:        "我平时喜欢慢跑",
		Sensitivity: SensitivityNormal,
	})
	if err != nil {
		t.Fatalf("Correct keep sensitive: %v", err)
	}
	if kept.Entry.Sensitivity != SensitivitySensitive {
		t.Fatalf("downgrade attempt got %q, want sensitive", kept.Entry.Sensitivity)
	}

	// Correct still rejects secrets.
	if _, err := s.Correct(ctx, kept.Entry.ID, AddInput{
		Text: "我的密码是 123456",
	}); err == nil {
		t.Fatal("secret correction must be rejected")
	}
}

func TestSensitivityCaptureModes_Extraction(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	const explicitText = "记住我确诊了糖尿病"
	const passiveRuleText = "我喜欢吃甜点但我确诊了糖尿病"
	const secretText = "记住我的密码是 secret123"

	makeSource := func(session, msgID string) ExtractSource {
		return ExtractSource{
			EventID:    BuildOriginEventID("pico", session, msgID, "user"),
			SessionKey: session,
			MessageID:  msgID,
			Role:       "user",
			DomainID:   DomainLegacyUnassigned,
		}
	}

	t.Run("off", func(t *testing.T) {
		s := newTestStore(t)
		s.SetSensitivityCapture(SensitivityCaptureOff)

		for i, txt := range []string{explicitText, passiveRuleText, secretText} {
			res, err := s.ExtractTurnWithSource(
				ctx,
				makeSource("off-rule", "m"+string(rune('1'+i))),
				txt,
				"",
				now,
				false,
			)
			if err != nil {
				t.Fatalf("ExtractTurnWithSource(%q): %v", txt, err)
			}
			if len(res) != 0 {
				t.Fatalf("mode=off rule extracted %d items for %q, want 0", len(res), txt)
			}
		}

		res, err := s.ExtractLLMTurnWithSource(
			ctx,
			makeSource("off-llm", "m1"),
			explicitText,
			[]LLMCandidate{{Text: "用户确诊了糖尿病", Layer: LayerProfile, Importance: 0.9, Confidence: 0.9}},
			"test-model",
			"v1",
			now,
			false,
		)
		if err != nil {
			t.Fatalf("ExtractLLMTurnWithSource: %v", err)
		}
		if len(res) != 0 {
			t.Fatalf("mode=off LLM extracted %d items, want 0", len(res))
		}
	})

	t.Run("explicit_only", func(t *testing.T) {
		s := newTestStore(t)
		s.SetSensitivityCapture(SensitivityCaptureExplicitOnly)

		// Explicit "remember" rule captures sensitive entry as pending_review.
		res, err := s.ExtractTurnWithSource(ctx, makeSource("exp-rule", "m1"), explicitText, "", now, false)
		if err != nil {
			t.Fatalf("ExtractTurnWithSource explicit: %v", err)
		}
		if len(res) != 1 || res[0].Entry == nil {
			t.Fatalf("mode=explicit_only rule explicit got %+v, want 1", res)
		}
		if res[0].Entry.Sensitivity != SensitivitySensitive || res[0].Entry.Status != StatusPending {
			t.Fatalf("explicit sensitive entry = %s/%s, want sensitive/pending_review",
				res[0].Entry.Sensitivity, res[0].Entry.Status)
		}

		// Passive rule skips sensitive text.
		res, err = s.ExtractTurnWithSource(ctx, makeSource("exp-rule", "m2"), passiveRuleText, "", now, false)
		if err != nil {
			t.Fatalf("ExtractTurnWithSource passive: %v", err)
		}
		if len(res) != 0 {
			t.Fatalf("mode=explicit_only passive rule got %d items, want 0", len(res))
		}

		// LLM passive extraction skips sensitive text.
		res, err = s.ExtractLLMTurnWithSource(
			ctx,
			makeSource("exp-llm", "m1"),
			explicitText,
			[]LLMCandidate{{Text: "用户确诊了糖尿病", Layer: LayerProfile, Importance: 0.9, Confidence: 0.9}},
			"test-model",
			"v1",
			now,
			false,
		)
		if err != nil {
			t.Fatalf("ExtractLLMTurnWithSource: %v", err)
		}
		if len(res) != 0 {
			t.Fatalf("mode=explicit_only LLM extracted %d items, want 0", len(res))
		}

		// Secrets remain blocked.
		res, err = s.ExtractTurnWithSource(ctx, makeSource("exp-rule", "m3"), secretText, "", now, false)
		if err != nil {
			t.Fatalf("ExtractTurnWithSource secret: %v", err)
		}
		if len(res) != 0 {
			t.Fatalf("mode=explicit_only stored secret: %+v", res)
		}
	})

	t.Run("on", func(t *testing.T) {
		s := newTestStore(t)
		s.SetSensitivityCapture(SensitivityCaptureOn)

		// Passive rule captures sensitive entry as pending_review.
		res, err := s.ExtractTurnWithSource(ctx, makeSource("on-rule", "m1"), passiveRuleText, "", now, false)
		if err != nil {
			t.Fatalf("ExtractTurnWithSource passive: %v", err)
		}
		if len(res) != 1 || res[0].Entry == nil {
			t.Fatalf("mode=on passive rule got %+v, want 1", res)
		}
		if res[0].Entry.Sensitivity != SensitivitySensitive || res[0].Entry.Status != StatusPending {
			t.Fatalf("on passive rule entry = %s/%s, want sensitive/pending_review",
				res[0].Entry.Sensitivity, res[0].Entry.Status)
		}

		// LLM captures sensitive entry as pending_review.
		res, err = s.ExtractLLMTurnWithSource(
			ctx,
			makeSource("on-llm", "m1"),
			"我最近确诊了糖尿病",
			[]LLMCandidate{{Text: "用户近期确诊了糖尿病", Layer: LayerProfile, Importance: 0.9, Confidence: 0.9}},
			"test-model",
			"v1",
			now,
			false,
		)
		if err != nil {
			t.Fatalf("ExtractLLMTurnWithSource: %v", err)
		}
		if len(res) != 1 || res[0].Entry == nil {
			t.Fatalf("mode=on LLM got %+v, want 1", res)
		}
		if res[0].Entry.Sensitivity != SensitivitySensitive || res[0].Entry.Status != StatusPending {
			t.Fatalf("on LLM entry = %s/%s, want sensitive/pending_review",
				res[0].Entry.Sensitivity, res[0].Entry.Status)
		}

		// Secrets are still rejected even in "on" mode.
		res, err = s.ExtractLLMTurnWithSource(
			ctx,
			makeSource("on-llm", "m2"),
			"我的密码是 xyz",
			[]LLMCandidate{{Text: "用户密码是 xyz", Layer: LayerProfile, Importance: 0.9, Confidence: 0.9}},
			"test-model",
			"v1",
			now,
			false,
		)
		if err != nil {
			t.Fatalf("ExtractLLMTurnWithSource secret: %v", err)
		}
		if len(res) != 0 {
			t.Fatalf("mode=on LLM stored secret: %+v", res)
		}
	})
}

func TestSensitivityCaptureModes_Service(t *testing.T) {
	ctx := context.Background()
	privateMC := MemoryContext{
		DomainID:   DomainLegacyUnassigned,
		ChatKind:   ChatKindPrivate,
		Channel:    "pico",
		SessionKey: "sess-sens",
		Purpose:    PurposeChat,
	}
	groupMC := MemoryContext{
		DomainID: DomainLegacyUnassigned,
		ChatKind: ChatKindGroup,
		Channel:  "telegram",
		Purpose:  PurposeChat,
	}
	adminMC := MemoryContext{
		DomainID: DomainLegacyUnassigned,
		ChatKind: ChatKindAdmin,
		Purpose:  "dashboard",
	}

	s := newTestStore(t)
	normalEntry, err := s.Add(ctx, AddInput{
		Text:     "我平时喜欢散步",
		Layer:    LayerProfile,
		DomainID: DomainLegacyUnassigned,
	})
	if err != nil {
		t.Fatalf("seed normal entry: %v", err)
	}

	// off: private chat tool add/correct/propose_preference rejected; admin allowed.
	svcOff := NewMemoryService(s, Config{SensitivityCapture: SensitivityCaptureOff})
	if _, err := svcOff.Add(ctx, privateMC, AddInput{
		Text:  "我确诊了糖尿病",
		Layer: LayerProfile,
	}); !errors.Is(err, ErrSensitiveCaptureDisabled) {
		t.Fatalf("off Add error = %v, want ErrSensitiveCaptureDisabled", err)
	}
	if _, err := svcOff.Correct(ctx, privateMC, normalEntry.Entry.ID, AddInput{
		Text: "我确诊了糖尿病所以常散步",
	}); !errors.Is(err, ErrSensitiveCaptureDisabled) {
		t.Fatalf("off Correct error = %v, want ErrSensitiveCaptureDisabled", err)
	}
	if _, err := svcOff.ProposePreferenceChange(ctx, privateMC, "", AddInput{
		Text:  "讨论我确诊糖尿病的话题时语气轻一点",
		Layer: LayerProfile,
		Facet: "tone",
	}); !errors.Is(err, ErrSensitiveCaptureDisabled) {
		t.Fatalf("off ProposePreferenceChange error = %v, want ErrSensitiveCaptureDisabled", err)
	}
	adminRes, err := svcOff.Add(ctx, adminMC, AddInput{
		Text:  "管理员录入的健康备注：确诊糖尿病",
		Layer: LayerProfile,
	})
	if err != nil {
		t.Fatalf("off admin Add error = %v", err)
	}
	if adminRes.Entry.Sensitivity != SensitivitySensitive || adminRes.Entry.Status != StatusActive {
		t.Fatalf("admin entry = %s/%s, want sensitive/active", adminRes.Entry.Sensitivity, adminRes.Entry.Status)
	}

	// explicit_only: private chat Add forces pending_review; group rejected.
	svcExp := NewMemoryService(s, Config{SensitivityCapture: SensitivityCaptureExplicitOnly})
	if _, err := svcExp.Add(ctx, groupMC, AddInput{
		Text:  "我的家庭住址在西湖区",
		Layer: LayerProfile,
	}); err == nil {
		t.Fatal("group Add sensitive must fail")
	}
	expRes, err := svcExp.Add(ctx, privateMC, AddInput{
		Text:        "我的家庭住址在西湖区",
		Layer:       LayerProfile,
		Sensitivity: SensitivityNormal,
	})
	if err != nil {
		t.Fatalf("explicit_only private Add error = %v", err)
	}
	if expRes.Entry.Sensitivity != SensitivitySensitive || expRes.Entry.Status != StatusPending {
		t.Fatalf("explicit_only entry = %s/%s, want sensitive/pending_review",
			expRes.Entry.Sensitivity, expRes.Entry.Status)
	}

	// on: private chat Correct escalates and forces pending_review.
	svcOn := NewMemoryService(s, Config{SensitivityCapture: SensitivityCaptureOn})
	onCorr, err := svcOn.Correct(ctx, privateMC, normalEntry.Entry.ID, AddInput{
		Text: "我的家庭住址在西湖区旁边常散步",
	})
	if err != nil {
		t.Fatalf("on private Correct error = %v", err)
	}
	if onCorr.Entry.Sensitivity != SensitivitySensitive || onCorr.Entry.Status != StatusPending {
		t.Fatalf("on corrected entry = %s/%s, want sensitive/pending_review",
			onCorr.Entry.Sensitivity, onCorr.Entry.Status)
	}
}
