package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/getkin/kin-openapi/openapi3"

	"xianyu-go/internal/chat"
	"xianyu-go/internal/db"
)

// TestChatQuoteContractOverHTTPAndWebSocket 验证 /api/v1/chat/messages 与 /api/v1/chat/ws 均按 OpenAPI 契约输出引用回复字段，且无引用消息保持原样。
func TestChatQuoteContractOverHTTPAndWebSocket(t *testing.T) {
	// srv、_, cleanup 保存已装配聊天应用服务和测试管理员/acc1 账号的服务实例。
	srv, _, cleanup := newTestServerWithChat(t)
	defer cleanup()
	// handler 保存测试路由入口。
	handler := srv.Router()
	// sessionCookie 是管理员登录后的有效会话凭证。
	sessionCookie := loginHelper(t, handler)
	// ctx 提供整个端到端契约验证的上下文。
	ctx := context.Background()
	// chatService 保存共享同一数据库的聊天领域服务，用于模拟实时入站推送。
	chatService := testChatDomain(srv)
	if chatService == nil {
		t.Fatal("test server missing chat domain service")
	}
	// accountID、selfUserID、chatID、buyerID 是非敏感测试账号和会话标识。
	accountID, selfUserID, chatID, buyerID := "acc1", "2201532626836", "70304902538", "3478498620"
	// session 保存会话基础元数据。
	session := db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲"}

	// 1. 准备我方文本（local-* + 平台 PNM）、买家文本、我方商品卡片三条原消息。
	// ourTextDraft 是我方文本出站消息。
	ourTextDraft, draftErr := chatService.CreateOutgoing(ctx, session, "HSR1979 还在，¥239")
	if draftErr != nil {
		t.Fatalf("CreateOutgoing: %v", draftErr)
	}
	// bindErr 保存回写文本平台 PNM ID 时的持久化错误。
	if _, bindErr := chatService.RecordOutgoingMessageWithMeta(ctx, session, ourTextDraft.MessageKey, "4479425483890.PNM", "", "text", ourTextDraft.Content, 1798807610658); bindErr != nil {
		t.Fatalf("bind outgoing text pnm: %v", bindErr)
	}
	// buyerTextErr 保存写入买家原始文本时的持久化错误。
	if _, _, buyerTextErr := chatService.RecordIncoming(ctx, chat.Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲",
		Text: "GI8722", MessageID: "4469220134340.PNM", ObservedAt: 1798810028402,
	}); buyerTextErr != nil {
		t.Fatalf("record buyer plain text: %v", buyerTextErr)
	}
	// ourCardDraft 是我方商品卡片出站消息。
	ourCardDraft, cardDraftErr := chatService.CreateOutgoingMedia(ctx, session, "item", `{"item_id":"1109568455133","title":"测试商品卡片","image_url":"https://img.example/card.jpg","price":"179"}`)
	if cardDraftErr != nil {
		t.Fatalf("CreateOutgoingMedia: %v", cardDraftErr)
	}
	// bindCardErr 保存回写商品卡片平台 PNM ID 时的持久化错误。
	if _, bindCardErr := chatService.RecordOutgoingMessageWithMeta(ctx, session, ourCardDraft.MessageKey, "4479425483999.PNM", "", "item", ourCardDraft.Content, 1798810030000); bindCardErr != nil {
		t.Fatalf("bind outgoing card pnm: %v", bindCardErr)
	}

	// 2. 启动 HTTP 测试服务并建立真实 /api/v1/chat/ws 连接，验证实时帧携带 reply_to 且通过 OpenAPI 校验。
	// ts 提供真实的 HTTP 与 WebSocket 监听端口。
	ts := httptest.NewServer(handler)
	defer ts.Close()
	// wsURL 是版本化聊天 WebSocket 端点地址。
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/chat/ws"
	// wsHeaders 携带管理员认证会话 Cookie。
	wsHeaders := http.Header{"Cookie": []string{sessionCookie.String()}}
	// wsCtx、wsCancel 限制 WebSocket 握手与读取超时。
	wsCtx, wsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wsCancel()
	// conn、_, dialErr 保存客户端聊天 WebSocket 连接。
	conn, _, dialErr := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{HTTPHeader: wsHeaders})
	if dialErr != nil {
		t.Fatalf("dial /api/v1/chat/ws: %v", dialErr)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	// readyEvent 消耗握手后的第一条 ready 帧。
	var readyEvent map[string]any
	// readReadyErr 保存读取握手就绪帧时的 WebSocket 错误。
	if readReadyErr := wsjson.Read(wsCtx, conn, &readyEvent); readReadyErr != nil || readyEvent["type"] != "ready" {
		t.Fatalf("read ready event=%+v err=%v", readyEvent, readReadyErr)
	}

	// 发送三条真实结构的实时引用回复：引用我方文本、引用买家自己文本、引用我方商品卡片。
	// liveQuotes 依次保存三条待注入的实时入站消息。
	liveQuotes := []chat.Incoming{
		{
			AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲",
			Text: "好了嗎", MessageID: "4469206347825.PNM", ObservedAt: 1798810033593,
			Raw: map[string]any{"1": map[string]any{"10": map[string]any{"_platform": "web", "extJson": `{"quickReply":"1","replyMessageId":"4479425483890.PNM","tag":"u"}`}}},
		},
		{
			AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲",
			Text: "上架", MessageID: "4479519169246.PNM", ObservedAt: 1798810244753,
			Raw: map[string]any{"1": map[string]any{"10": map[string]any{"_platform": "ios", "replyMessageId": "4469220134340.PNM", "extJson": `{"replyMessageId":"4469220134340.PNM"}`}}},
		},
		{
			AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲",
			Text: "看这个卡片", MessageID: "4479519169250.PNM", ObservedAt: 1798810250000,
			Raw: map[string]any{"1": map[string]any{"10": map[string]any{"_platform": "web", "extJson": `{"replyMessageId":"4479425483999.PNM"}`}}},
		},
	}
	// document 保存 OpenAPI 契约文档；wsSchema 和 pageSchema 分别约束 WS 事件与历史分页响应。
	document, _ := cachedOpenAPIContract(t)
	// wsSchema 约束 /api/v1/chat/ws 推送帧。
	wsSchema := document.Components.Schemas["ChatWebSocketEvent"].Value
	// pageSchema 约束 GET /api/v1/chat/messages 响应。
	pageSchema := document.Components.Schemas["ChatMessagePage"].Value

	// incoming 遍历注入三条引用回复并逐条校验 WS 帧内容及 OpenAPI 契约。
	for _, incoming := range liveQuotes {
		// recordErr 保存注入实时引用回复时的持久化错误。
		if _, _, recordErr := chatService.RecordIncoming(ctx, incoming); recordErr != nil {
			t.Fatalf("RecordIncoming %s: %v", incoming.MessageID, recordErr)
		}
		// wsPayload 保存浏览器端通过 /api/v1/chat/ws 收到的实时 JSON 对象。
		var wsPayload map[string]any
		// readErr 保存读取实时消息推送帧时的 WebSocket 错误。
		if readErr := wsjson.Read(wsCtx, conn, &wsPayload); readErr != nil {
			t.Fatalf("read ws event for %s: %v", incoming.MessageID, readErr)
		}
		// schemaErr 保存 OpenAPI ChatWebSocketEvent 契约校验失败原因。
		if schemaErr := wsSchema.VisitJSON(wsPayload, openapi3.EnableJSONSchema2020()); schemaErr != nil {
			t.Fatalf("ws event schema violation for %s: %v", incoming.MessageID, schemaErr)
		}
		// messageMap 保存推送帧中的消息主体对象。
		messageMap, _ := wsPayload["message"].(map[string]any)
		// replyMap 保存推送消息中的 reply_to 引用对象。
		replyMap, _ := messageMap["reply_to"].(map[string]any)
		if replyMap == nil || replyMap["message_id"] == "" {
			t.Fatalf("ws event missing reply_to for %s: %+v", incoming.MessageID, messageMap)
		}
	}

	// 3. 调用 GET /api/v1/chat/messages 验证历史接口按 OpenAPI 返回全部 6 条消息，且无引用消息不含 reply_to。
	// req 构造带管理员会话的 GET /api/v1/chat/messages 请求。
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/chat/messages?account_id="+accountID+"&chat_id="+chatID+"&limit=20", nil)
	if reqErr != nil {
		t.Fatalf("new http request: %v", reqErr)
	}
	req.AddCookie(sessionCookie)
	// resp、doErr 保存 HTTP 响应结果。
	resp, doErr := ts.Client().Do(req)
	if doErr != nil {
		t.Fatalf("GET /api/v1/chat/messages: %v", doErr)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	// pagePayload 保存解码后的 HTTP 历史响应 JSON。
	var pagePayload map[string]any
	// decodeErr 保存解析历史分页 JSON 响应体时的错误。
	if decodeErr := json.NewDecoder(resp.Body).Decode(&pagePayload); decodeErr != nil {
		t.Fatalf("decode page response: %v", decodeErr)
	}
	// pageSchemaErr 保存 OpenAPI ChatMessagePage 契约校验失败原因。
	if pageSchemaErr := pageSchema.VisitJSON(pagePayload, openapi3.EnableJSONSchema2020()); pageSchemaErr != nil {
		t.Fatalf("ChatMessagePage schema violation: %v", pageSchemaErr)
	}
	// rawMessages 保存响应中的消息数组。
	rawMessages, _ := pagePayload["messages"].([]any)
	if len(rawMessages) != 6 {
		t.Fatalf("messages len=%d, want 6", len(rawMessages))
	}
	// byKey 按 message_key 建立索引以便断言无引用消息与各类引用消息字段。
	byKey := make(map[string]map[string]any, len(rawMessages))
	// rawItem 遍历单条响应消息。
	for _, rawItem := range rawMessages {
		// item 保存单条消息 JSON 对象。
		item, _ := rawItem.(map[string]any)
		// key 保存当前消息键。
		key, _ := item["message_key"].(string)
		byKey[key] = item
	}
	// hasReplyOnPlain 确认普通无引用消息不包含 reply_to 键。
	if _, hasReplyOnPlain := byKey["4469220134340.PNM"]["reply_to"]; hasReplyOnPlain {
		t.Fatalf("plain message should omit reply_to: %+v", byKey["4469220134340.PNM"])
	}
	// quoteOurReply 验证引用我方文本字段完整。
	quoteOurReply, _ := byKey["4469206347825.PNM"]["reply_to"].(map[string]any)
	if quoteOurReply["message_id"] != "4479425483890.PNM" || quoteOurReply["direction"] != "outgoing" || quoteOurReply["sender_name"] != "我" || quoteOurReply["message_type"] != "text" || quoteOurReply["content"] != "HSR1979 还在，¥239" {
		t.Fatalf("unexpected HTTP quote of outgoing text: %+v", quoteOurReply)
	}
	// quoteSelfReply 验证引用买家自己文本字段完整。
	quoteSelfReply, _ := byKey["4479519169246.PNM"]["reply_to"].(map[string]any)
	if quoteSelfReply["message_id"] != "4469220134340.PNM" || quoteSelfReply["direction"] != "incoming" || quoteSelfReply["sender_id"] != buyerID || quoteSelfReply["sender_name"] != "买家甲" || quoteSelfReply["content"] != "GI8722" {
		t.Fatalf("unexpected HTTP quote of buyer text: %+v", quoteSelfReply)
	}
	// quoteCardReply 验证引用非文本商品卡片带出类型、item_id 与标题摘要。
	quoteCardReply, _ := byKey["4479519169250.PNM"]["reply_to"].(map[string]any)
	if quoteCardReply["message_id"] != "4479425483999.PNM" || quoteCardReply["direction"] != "outgoing" || quoteCardReply["message_type"] != "item" || quoteCardReply["item_id"] != "1109568455133" || quoteCardReply["content"] != "测试商品卡片" {
		t.Fatalf("unexpected HTTP quote of item card: %+v", quoteCardReply)
	}
}
