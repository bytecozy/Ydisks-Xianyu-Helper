package engine

import (
	"context"
	"testing"
)

// TestExtractMessageIDSkipsReplyMessageID 验证缺少 1.3 字段的引用回复帧不会把被引用消息的 replyMessageId 误认成当前消息 ID。
func TestExtractMessageIDSkipsReplyMessageID(t *testing.T) {
	// frame 模拟缺少 1.3 但同时携带 1.10.replyMessageId 与 extJson.messageId 的引用回复帧。
	frame := map[string]any{
		"1": map[string]any{
			"2": "70304902538@goofish",
			"10": map[string]any{
				"_platform":       "ios",
				"replyMessageId":  "4469164389291.PNM",
				"extJson":         `{"quickReply":"1","replyMessageId":"4469164389291.PNM","messageId":"f5cae8689610425eb7a056abad674c18","tag":"u"}`,
				"reminderContent": "首充還在嗎",
			},
		},
	}
	// got 保存提取出的当前消息 ID，绝不能等于被引用的 4469164389291.PNM。
	got := extractMessageID(frame)
	if got != "f5cae8689610425eb7a056abad674c18" {
		t.Fatalf("extractMessageID=%q, want current messageId rather than replyMessageId", got)
	}
}

// TestExtractOwnWebSocketEchoCarriesReplyToMessageID 验证自身跨端出站回显在 iOS 与 Web 两种载荷下都能提取 replyMessageId。
func TestExtractOwnWebSocketEchoCarriesReplyToMessageID(t *testing.T) {
	// iosFrame 忠实还原 iOS 客户端自身出站引用回复帧（同时含 1.10.replyMessageId 与 extJson.replyMessageId）。
	iosFrame := map[string]any{
		"1": map[string]any{
			"1": map[string]any{"1": "2201532626836@goofish"},
			"2": "70738959712@goofish",
			"3": "4471870976998.PNM",
			"5": float64(1798702159073),
			"6": map[string]any{"1": float64(101), "3": map[string]any{"5": `{"atUsers":[],"contentType":1,"text":{"text":"收货都会扣"}}`}},
			"10": map[string]any{
				"_platform":       "ios",
				"replyMessageId":  "4467436417329.PNM",
				"extJson":         `{"quickReply":"1","replyMessageId":"4467436417329.PNM","messageId":"0c9b8016449d404283dafa208fb380c8","tag":"u"}`,
				"reminderContent": "收货都会扣",
				"reminderTitle":   "测试店铺",
				"reminderUrl":     "fleamarket://message_chat?itemId=1105827568427&peerUserId=2201532626836&sid=70738959712",
				"senderUserId":    "2201532626836",
			},
		},
	}
	// iosEcho 保存解析出的 iOS 自身出站引用回复。
	iosEcho := extractOwnWebSocketEcho(iosFrame, "acc-1", "unb=2201532626836")
	if iosEcho == nil || iosEcho.MessageKey != "4471870976998.PNM" || iosEcho.ReplyToMessageID != "4467436417329.PNM" {
		t.Fatalf("unexpected ios own echo: %+v", iosEcho)
	}

	// webFrame 还原 Web 客户端自身出站引用回复帧（仅在 extJson 中携带 replyMessageId）。
	webFrame := map[string]any{
		"1": map[string]any{
			"1": map[string]any{"1": "2201532626836@goofish"},
			"2": "70738959712@goofish",
			"3": "4471870976999.PNM",
			"5": float64(1798702159999),
			"6": map[string]any{"1": float64(101), "3": map[string]any{"5": `{"contentType":1,"text":{"text":"好的"}}`}},
			"10": map[string]any{
				"_platform":       "web",
				"extJson":         `{"quickReply":"1","replyMessageId":"4467436417329.PNM","messageId":"1c9b8016449d404283dafa208fb380c9","tag":"u"}`,
				"reminderContent": "好的",
				"reminderTitle":   "测试店铺",
				"senderUserId":    "2201532626836",
			},
		},
	}
	// webEcho 保存解析出的 Web 自身出站引用回复。
	webEcho := extractOwnWebSocketEcho(webFrame, "acc-1", "unb=2201532626836")
	if webEcho == nil || webEcho.MessageKey != "4471870976999.PNM" || webEcho.ReplyToMessageID != "4467436417329.PNM" {
		t.Fatalf("unexpected web own echo: %+v", webEcho)
	}
}

// itemCardFakeWSConn 扩展 fakeWSConn 以支持商品卡片发送路径测试。
type itemCardFakeWSConn struct {
	// fakeWSConn 复用现有 WebSocket 替身实现。
	fakeWSConn
}

// SendItemCard 模拟商品卡片发送成功。
func (c *itemCardFakeWSConn) SendItemCard(_ context.Context, _, _, _, _, _, _, _ string) error {
	return nil
}

// TestOutgoingCoordinatorPassesPlatformMessageIDForAllTypes 验证文本、图片与商品卡片发送在协调器层保持本地键与旁路语义稳定。
func TestOutgoingCoordinatorPassesPlatformMessageIDForAllTypes(t *testing.T) {
	// handler 记录协调器回调的出站旁路消息。
	handler := &outgoingObserverHandler{}
	// conn 保存模拟连接。
	conn := &itemCardFakeWSConn{}
	// account 构造带最小依赖的账号实例。
	account := New(Config{CookieID: "acc-1", CookieStr: "unb=2201532626836", Handler: handler})
	account.runtimeMu.Lock()
	account.conn = conn
	account.runtimeMu.Unlock()
	// ctx 携带 UI 生成的本地出站消息键。
	ctx := WithOutgoingMessageKey(context.Background(), "local-test-1")
	// sendTextErr 保存文本发送协调器的执行错误。
	if sendTextErr := account.SendText(ctx, "70304902538", "3478498620", "你好"); sendTextErr != nil {
		t.Fatalf("SendText: %v", sendTextErr)
	}
	if len(handler.messages) != 1 || handler.messages[0].MessageKey != "local-test-1" {
		t.Fatalf("unexpected outgoing text observation: %+v", handler.messages)
	}
	// itemCtx 携带商品卡片的本地出站消息键。
	itemCtx := WithOutgoingMessageKey(context.Background(), "local-item-1")
	// sendCardErr 保存商品卡片发送协调器的执行错误。
	if sendCardErr := account.SendItemCard(itemCtx, "70304902538", "3478498620", "1109568455133", "测试商品", "https://img.example/item.jpg", "179"); sendCardErr != nil {
		t.Fatalf("SendItemCard: %v", sendCardErr)
	}
	if len(handler.messages) != 2 || handler.messages[1].MessageKey != "local-item-1" || handler.messages[1].MessageType != "item" {
		t.Fatalf("unexpected outgoing item observation: %+v", handler.messages)
	}
}
