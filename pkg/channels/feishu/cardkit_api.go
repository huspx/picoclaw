//go:build amd64 || arm64 || riscv64 || mips64 || ppc64

package feishu

import (
	"context"
	"encoding/json"
	"errors"

	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
)

// The entity is private until the IM request. Only an ambiguous IM receipt
// can make a fallback unsafe at this point. Cache both kinds of failure.
func (s *cardKitStream) ensure(ctx context.Context) error {
	if s.messageID != "" || s.createErr != nil {
		return s.createErr
	}
	req := larkcardkit.NewCreateCardReqBuilder().Body(larkcardkit.NewCreateCardReqBodyBuilder().
		Type("card_json").Data(encodeCardKit(cardKitSnapshot{}, false)).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Create(ctx, req)
	switch {
	case err != nil || resp == nil:
		s.createErr = errors.New("card entity creation failed")
	case !resp.Success():
		s.createErr = s.apiError("card create", resp.Code)
	case resp.Data == nil || resp.Data.CardId == nil || *resp.Data.CardId == "":
		s.createErr = errors.New("card entity ID missing")
	default:
		s.cardID = *resp.Data.CardId
		ref, _ := json.Marshal(map[string]any{"type": "card", "data": map[string]string{"card_id": s.cardID}})
		s.messageID, s.createErr = s.c.sendCardWithOptions(ctx, s.chat, string(ref), s.opts)
		if s.createErr == nil && s.messageID == "" {
			s.createErr = &cardKitDeliveryError{operation: "message receipt", unknown: true}
		}
		var rejection *cardKitDeliveryError
		if s.createErr != nil && (!errors.As(s.createErr, &rejection) || rejection.unknown) {
			s.mu.Lock()
			s.unknown = true
			s.mu.Unlock()
		}
	}
	return s.createErr
}

func (s *cardKitStream) apiError(op string, code int) error {
	s.c.invalidateTokenOnAuthError(code)
	return &cardKitDeliveryError{operation: op, code: code}
}

func (s *cardKitStream) content(ctx context.Context, content string) error {
	s.sequence++
	req := larkcardkit.NewContentCardElementReqBuilder().CardId(s.cardID).ElementId(cardKitAnswerID).
		Body(larkcardkit.NewContentCardElementReqBodyBuilder().Content(content).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.CardElement.Content(ctx, req)
	if err != nil || resp == nil {
		return &cardKitDeliveryError{operation: "card content", unknown: true}
	}
	if !resp.Success() {
		return s.apiError("card content", resp.Code)
	}
	return nil
}

func (s *cardKitStream) updateCard(ctx context.Context, data string) error {
	s.sequence++
	card := larkcardkit.NewCardBuilder().Type("card_json").Data(data).Build()
	req := larkcardkit.NewUpdateCardReqBuilder().CardId(s.cardID).
		Body(larkcardkit.NewUpdateCardReqBodyBuilder().Card(card).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Update(ctx, req)
	if err != nil || resp == nil {
		return &cardKitDeliveryError{operation: "card update", unknown: true}
	}
	if !resp.Success() {
		return s.apiError("card update", resp.Code)
	}
	return nil
}

func (s *cardKitStream) settings(ctx context.Context, enabled bool) error {
	s.sequence++
	data, _ := json.Marshal(map[string]any{"config": map[string]bool{"streaming_mode": enabled}})
	req := larkcardkit.NewSettingsCardReqBuilder().CardId(s.cardID).
		Body(larkcardkit.NewSettingsCardReqBodyBuilder().Settings(string(data)).Sequence(s.sequence).Build()).Build()
	resp, err := s.c.client.Cardkit.V1.Card.Settings(ctx, req)
	if err != nil || resp == nil {
		return &cardKitDeliveryError{operation: "card settings", unknown: true}
	}
	if !resp.Success() && (enabled || resp.Code != 200850) {
		return s.apiError("card settings", resp.Code)
	}
	return nil
}
