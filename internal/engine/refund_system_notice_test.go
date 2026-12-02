package engine

import (
	"context"
	"testing"
)

func TestExtractRefundSystemNoticeCapturesRefundCardsWithoutEnteringReplyChain(t *testing.T) {
	refundReq := map[string]any{
		"1": map[string]any{
			"2": "512790710@goofish",
			"10": map[string]any{
				"reminderContent": "[我发起了退款申请]",
				"senderUserId":    "2200694753323",
				"senderNick":      "买家A",
				"reminderUrl":     "fleamarket://message_chat?itemId=1094004718612&peerUserId=2200694753323",
				"extJson":         `{"contentType":"26","messageId":"msg-ref-1"}`,
			},
		},
	}
	if chat := extractChatMessage(refundReq, "acc-1", "unb=2201532626836"); chat != nil {
		t.Fatalf("refund card must not enter regular buyer chat extraction: %+v", chat)
	}
	notice := extractRefundSystemNotice(refundReq, "acc-1", "unb=2201532626836")
	if notice == nil || notice.ChatID != "512790710" || notice.SenderUserID != "2200694753323" || notice.Text != "[我发起了退款申请]" {
		t.Fatalf("unexpected refund request notice: %+v", notice)
	}

	refundDone := map[string]any{
		"1": map[string]any{
			"2": "512790710@goofish",
			"10": map[string]any{
				"reminderContent": "[退款成功，钱款已原路退返]",
				"senderUserId":    "2201532626836",
				"reminderUrl":     "fleamarket://message_chat?itemId=1094004718612&peerUserId=2200694753323",
				"extJson":         `{"contentType":"14","messageId":"msg-ref-2"}`,
			},
		},
	}
	doneNotice := extractRefundSystemNotice(refundDone, "acc-1", "unb=2201532626836")
	if doneNotice == nil || doneNotice.SenderUserID != "2200694753323" || doneNotice.Text != "[退款成功，钱款已原路退返]" {
		t.Fatalf("refund done notice should map self sender to peer buyer: %+v", doneNotice)
	}

	noise := map[string]any{
		"1": map[string]any{
			"2": "512790710@goofish",
			"10": map[string]any{
				"reminderContent": "有蚂蚁森林能量可领",
				"senderUserId":    "2200694753323",
				"extJson":         `{"contentType":"14","messageId":"msg-noise"}`,
			},
		},
	}
	if got := extractRefundSystemNotice(noise, "acc-1", "unb=2201532626836"); got != nil {
		t.Fatalf("non-refund system notice must be ignored: %+v", got)
	}

	var recorded []ChatMessage
	dispatcher := newMessageDispatcher(messageDispatcherConfig{
		CookieID:      "acc-1",
		CurrentCookie: func() string { return "unb=2201532626836" },
		CurrentHandler: func() Handler {
			return refundNoticeTestHandler{onChat: func(msg ChatMessage) { recorded = append(recorded, msg) }}
		},
	})
	dispatcher.handleMessage(refundReq)
	dispatcher.handleMessage(refundDone)
	if len(recorded) != 2 {
		t.Fatalf("expected 2 recorded system notices, got %d", len(recorded))
	}
}

type refundNoticeTestHandler struct {
	Handler
	onChat func(ChatMessage)
}

func (h refundNoticeTestHandler) HandleSystemChatNotice(_ context.Context, msg ChatMessage) error {
	h.onChat(msg)
	return nil
}
