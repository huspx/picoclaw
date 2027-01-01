//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
)

func feishuTransportError(operation string, err error) error {
	var dialErr *larkcore.DialFailedError
	return &cardKitDeliveryError{operation: operation, unknown: !errors.As(err, &dialErr)}
}

// The SDK decodes a missing code into zero. Only an explicit success on a
// successful HTTP request confirms delivery. A 4xx can carry a known refusal.
func feishuAPIReceipt(resp *larkcore.ApiResp) (int, bool) {
	var result struct {
		Code *int `json:"code"`
	}
	if resp == nil || json.Unmarshal(resp.RawBody, &result) != nil || result.Code == nil {
		return 0, false
	}
	code := *result.Code
	return code, (resp.StatusCode >= 200 && resp.StatusCode < 300) ||
		(code != 0 && resp.StatusCode >= 400 && resp.StatusCode < 500)
}

// The IM reference contains only a progress placeholder. Its receipt never
// proves delivery of the answer, but creation must not be replayed either.
func (s *cardKitStream) ensure(ctx context.Context) error {
	if s.messageID != "" || s.createErr != nil {
		return s.createErr
	}
	req := larkcardkit.NewCreateCardReqBuilder().Body(larkcardkit.NewCreateCardReqBodyBuilder().
		Type("card_json").Data(encodeCardKit(cardKitSnapshot{}, false)).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Create(ctx, req)
	if err != nil || resp == nil {
		s.createErr = feishuTransportError("card create", err)
	} else {
		if s.createErr = s.c.checkReceipt("card create", resp.ApiResp); s.createErr != nil {
			return s.createErr
		}
		if resp.Data == nil || resp.Data.CardId == nil || *resp.Data.CardId == "" {
			s.createErr = &cardKitDeliveryError{operation: "card create", unknown: true}
			return s.createErr
		}
		s.cardID = *resp.Data.CardId
		ref, _ := json.Marshal(map[string]any{"type": "card", "data": map[string]string{"card_id": s.cardID}})
		s.messageID, s.createErr = s.c.sendCardWithOptions(ctx, s.chat, string(ref), s.opts)
	}
	return s.createErr
}

func (c *FeishuChannel) checkReceipt(op string, resp *larkcore.ApiResp) error {
	code, known := feishuAPIReceipt(resp)
	if !known {
		return &cardKitDeliveryError{operation: op, unknown: true}
	}
	if code == 0 {
		return nil
	}
	c.invalidateTokenOnAuthError(code)
	return &cardKitDeliveryError{operation: op, code: code}
}

func (s *cardKitStream) content(ctx context.Context, content string) error {
	s.sequence++
	req := larkcardkit.NewContentCardElementReqBuilder().CardId(s.cardID).ElementId(cardKitAnswerID).
		Body(larkcardkit.NewContentCardElementReqBodyBuilder().Content(content).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.CardElement.Content(ctx, req)
	if err != nil || resp == nil {
		return feishuTransportError("card content", err)
	}
	return s.c.checkReceipt("card content", resp.ApiResp)
}

func (s *cardKitStream) updateCard(ctx context.Context, data string) error {
	s.sequence++
	card := larkcardkit.NewCardBuilder().Type("card_json").Data(data).Build()
	req := larkcardkit.NewUpdateCardReqBuilder().CardId(s.cardID).
		Body(larkcardkit.NewUpdateCardReqBodyBuilder().Card(card).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Update(ctx, req)
	if err != nil || resp == nil {
		return feishuTransportError("card update", err)
	}
	return s.c.checkReceipt("card update", resp.ApiResp)
}

func (s *cardKitStream) settings(ctx context.Context, enabled bool) error {
	s.sequence++
	data, _ := json.Marshal(map[string]any{"config": map[string]bool{"streaming_mode": enabled}})
	req := larkcardkit.NewSettingsCardReqBuilder().CardId(s.cardID).
		Body(larkcardkit.NewSettingsCardReqBodyBuilder().Settings(string(data)).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Settings(ctx, req)
	if err != nil || resp == nil {
		return feishuTransportError("card settings", err)
	}
	err = s.c.checkReceipt("card settings", resp.ApiResp)
	var refusal *cardKitDeliveryError
	if !enabled && errors.As(err, &refusal) && refusal.code == 200850 {
		return nil
	}
	return err
}
