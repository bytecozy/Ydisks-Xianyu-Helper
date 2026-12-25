package engine

import (
	"context"
	"testing"
)

// TestExtractRefundSystemNoticeCapturesRefundCardsWithoutEnteringReplyChain 验证退款系统卡片不会进入普通自动回复链，但会被独立提取并落库广播。
func TestExtractRefundSystemNoticeCapturesRefundCardsWithoutEnteringReplyChain(t *testing.T) {
	// refundReq 模拟买家发起退款申请时的 contentType=26 系统卡片原始负载。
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
	// chat 是按普通买家聊天规则尝试解析的结果，退款系统卡片必须返回 nil。
	if chat := extractChatMessage(refundReq, "acc-1", "unb=2201532626836"); chat != nil {
		t.Fatalf("refund card must not enter regular buyer chat extraction: %+v", chat)
	}
	// notice 是提取出的退款申请系统卡片消息。
	notice := extractRefundSystemNotice(refundReq, "acc-1", "unb=2201532626836")
	if notice == nil || notice.ChatID != "512790710" || notice.SenderUserID != "2200694753323" || notice.Text != "[我发起了退款申请]" {
		t.Fatalf("unexpected refund request notice: %+v", notice)
	}

	// refundDone 模拟退款成功时的 contentType=14 系统卡片，发送者为卖家自身时需要映射到对端买家。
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
	// doneNotice 是提取出的退款完成系统卡片消息。
	doneNotice := extractRefundSystemNotice(refundDone, "acc-1", "unb=2201532626836")
	if doneNotice == nil || doneNotice.SenderUserID != "2200694753323" || doneNotice.Text != "[退款成功，钱款已原路退返]" {
		t.Fatalf("refund done notice should map self sender to peer buyer: %+v", doneNotice)
	}

	// noise 模拟与退款无关的平台推广系统通知，必须被过滤忽略。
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
	// got 是尝试解析无关系统通知的结果，预期为 nil。
	if got := extractRefundSystemNotice(noise, "acc-1", "unb=2201532626836"); got != nil {
		t.Fatalf("non-refund system notice must be ignored: %+v", got)
	}

	// recorded 收集消息分发器转发给系统卡片端口的全部通知。
	var recorded []ChatMessage
	// dispatcher 是注入测试处理器的消息分发器实例。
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

// refundNoticeTestHandler 模拟实现系统卡片回调接口的引擎处理器。
type refundNoticeTestHandler struct {
	// Handler 嵌入默认引擎处理器接口，仅覆写系统卡片接收方法。
	Handler
	// onChat 在收到系统卡片时被测试回调以记录消息内容。
	onChat func(ChatMessage)
}

// HandleSystemChatNotice 将收到的退款系统卡片转交给测试记录回调。
func (h refundNoticeTestHandler) HandleSystemChatNotice(_ context.Context, msg ChatMessage) error {
	h.onChat(msg)
	return nil
}
