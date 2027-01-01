package db

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestChatStoreQuotePersistenceAndPlatformBinding 验证引用回复落库、平台 PNM 标识绑定与延迟到达原消息补齐。
func TestChatStoreQuotePersistenceAndPlatformBinding(t *testing.T) {
	// store、cleanup 保存独立 SQLite 内存测试库及清理函数。
	store, cleanup := newTestDB(t)
	defer cleanup()
	// ctx 提供测试数据库调用上下文。
	ctx := context.Background()
	// userID 是测试管理用户主键。
	var userID int64
	// userErr 保存插入测试管理员记录时的数据库错误。
	if userErr := store.DB.QueryRowContext(ctx, `INSERT INTO users (username,email,password_hash) VALUES (?,?,?) RETURNING id`, "quote-user", "quote@example.com", "hash").Scan(&userID); userErr != nil {
		t.Fatalf("create user: %v", userErr)
	}
	// accountID 是测试闲鱼账号标识。
	accountID := "acc-quote"
	// createCookieErr 保存创建测试闲鱼账号记录时的数据库错误。
	if createCookieErr := store.Cookies.CreateOwned(ctx, accountID, "unb=2201532626836", userID); createCookieErr != nil {
		t.Fatalf("create cookie: %v", createCookieErr)
	}
	// session 保存同账号同会话的非敏感测试上下文。
	session := ChatSession{CookieID: accountID, ChatID: "70304902538", BuyerID: "3478498620", BuyerName: "测试买家"}

	// outgoing 保存本程序以 local-* 键发送的出站消息。
	outgoing, _, saveOutErr := store.Chats.SaveMessage(ctx, session, ChatMessage{
		MessageKey: "local-8cb9b8f60040ccea75a77fbb01dc327e", Direction: "outgoing",
		SenderID: accountID, SenderName: "我", MessageType: "text",
		Content: "HSR1979 还在，¥239。首充双倍用没用过我确认下，一会回你", Status: "sent", SentAt: 1798807610658, ObservedAt: 1798807610658,
	}, false)
	if saveOutErr != nil || outgoing == nil {
		t.Fatalf("save outgoing: %v", saveOutErr)
	}
	// bindErr 验证向 local-* 出站消息绑定平台返回的 PNM ID，并确认二次绑定不会覆盖原值。
	if bindErr := store.Chats.BindPlatformMessageID(ctx, accountID, outgoing.MessageKey, "4479425483890.PNM"); bindErr != nil {
		t.Fatalf("bind platform message id: %v", bindErr)
	}
	// rebindErr 验证二次绑定不会覆盖已写入的平台 PNM 标识。
	if rebindErr := store.Chats.BindPlatformMessageID(ctx, accountID, outgoing.MessageKey, "9999999999999.PNM"); rebindErr != nil {
		t.Fatalf("rebind platform message id: %v", rebindErr)
	}
	// foundByPlatformID 验证能通过 platform_message_id 定位到 local-* 出站记录。
	foundByPlatformID, findErr := store.Chats.FindMessageByPlatformID(ctx, accountID, session.ChatID, "4479425483890.PNM")
	if findErr != nil || foundByPlatformID.MessageKey != outgoing.MessageKey || foundByPlatformID.PlatformMessageID != "4479425483890.PNM" {
		t.Fatalf("FindMessageByPlatformID=%+v err=%v", foundByPlatformID, findErr)
	}
	// crossChatErr 验证跨会话隔离，不能命中其他会话的同 ID 消息。
	if _, crossChatErr := store.Chats.FindMessageByPlatformID(ctx, accountID, "other-chat", "4479425483890.PNM"); !errors.Is(crossChatErr, ErrNotFound) {
		t.Fatalf("cross-chat lookup err=%v, want ErrNotFound", crossChatErr)
	}

	// quoteOfOutgoing 是引用我方出站文本构建的完整引用快照。
	quoteOfOutgoing := BuildChatMessageQuote("4479425483890.PNM", foundByPlatformID)
	// replySaved 保存带引用快照的买家实时回复。
	replySaved, _, replyErr := store.Chats.SaveMessage(ctx, session, ChatMessage{
		MessageKey: "4469206347825.PNM", Direction: "incoming", SenderID: "3478498620", SenderName: "测试买家",
		MessageType: "text", Content: "好了嗎", Status: "received", SentAt: 1798810033593, ReplyTo: quoteOfOutgoing, ObservedAt: 1798810033593,
	}, true)
	if replyErr != nil || replySaved == nil || replySaved.ReplyTo == nil {
		t.Fatalf("save reply with quote: msg=%+v err=%v", replySaved, replyErr)
	}
	if replySaved.ReplyTo.MessageID != "4479425483890.PNM" || replySaved.ReplyTo.Direction != "outgoing" || replySaved.ReplyTo.SenderName != "我" || replySaved.ReplyTo.MessageType != "text" || !strings.Contains(replySaved.ReplyTo.Content, "HSR1979") {
		t.Fatalf("unexpected saved reply_to: %+v", replySaved.ReplyTo)
	}

	// deferredReply 保存原消息尚未入库时的引用回复（仅携带 message_id）。
	if _, _, deferredErr := store.Chats.SaveMessage(ctx, session, ChatMessage{
		MessageKey: "4479519169246.PNM", Direction: "incoming", SenderID: "3478498620", SenderName: "测试买家",
		MessageType: "text", Content: "上架", Status: "received", SentAt: 1798810244753,
		ReplyTo: BuildChatMessageQuote("4469220134340.PNM", nil), ObservedAt: 1798810244753,
	}, true); deferredErr != nil {
		t.Fatalf("save deferred reply: %v", deferredErr)
	}
	// lateTarget 模拟稍后通过历史翻页补入的原消息。
	if _, _, lateErr := store.Chats.SaveMessage(ctx, session, ChatMessage{
		MessageKey: "4469220134340.PNM", Direction: "incoming", SenderID: "3478498620", SenderName: "测试买家",
		MessageType: "text", Content: "GI8722", Status: "received", SentAt: 1798810028402,
	}, false); lateErr != nil {
		t.Fatalf("save late target: %v", lateErr)
	}

	// listed 保存读取出的完整消息页，验证无引用消息不带 reply_to、已引用消息保留快照、延迟目标按读时补齐。
	listed, listErr := store.Chats.ListMessages(ctx, userID, accountID, session.ChatID, 0, 20)
	if listErr != nil || len(listed) != 4 {
		t.Fatalf("ListMessages len=%d err=%v", len(listed), listErr)
	}
	// plainJSON 验证普通出站消息不输出 reply_to 与 platform_message_id 字段。
	plainJSON, marshalPlainErr := json.Marshal(listed[0])
	if marshalPlainErr != nil {
		t.Fatalf("marshal plain message: %v", marshalPlainErr)
	}
	if strings.Contains(string(plainJSON), "reply_to") || strings.Contains(string(plainJSON), "platform_message_id") {
		t.Fatalf("plain message leaked extra fields: %s", string(plainJSON))
	}
	// hydrated 是延迟补齐的“上架”引用回复，必须已自动补出 GI8722 快照。
	hydrated := listed[3]
	if hydrated.MessageKey != "4479519169246.PNM" || hydrated.ReplyTo == nil || hydrated.ReplyTo.Direction != "incoming" || hydrated.ReplyTo.Content != "GI8722" || hydrated.ReplyTo.SenderID != "3478498620" {
		t.Fatalf("hydrated reply_to mismatch: %+v", hydrated.ReplyTo)
	}
}

// TestBuildChatMessageQuoteCoversTypesAndTruncation 验证文本截断、商品卡片提取、图片与缺失原消息的引用构建规则。
func TestBuildChatMessageQuoteCoversTypesAndTruncation(t *testing.T) {
	if BuildChatMessageQuote("   ", nil) != nil {
		t.Fatal("empty replyToID should return nil")
	}
	// longText 构造超过 200 个中文字符的文本以验证按完整字符截断并追加省略号。
	longText := strings.Repeat("测", 215)
	// textQuote 保存截断后的文本引用快照。
	textQuote := BuildChatMessageQuote("pnm-text", &ChatMessage{Direction: "incoming", SenderID: "buyer-1", SenderName: "买家", MessageType: "text", Content: longText})
	if textQuote == nil || len([]rune(textQuote.Content)) != maxQuoteTextRunes+1 || !strings.HasSuffix(textQuote.Content, "…") {
		t.Fatalf("unexpected truncated text quote: %+v", textQuote)
	}
	// itemQuote 验证商品卡片引用同时输出 message_type=item、item_id 与商品标题摘要。
	itemQuote := BuildChatMessageQuote("pnm-item", &ChatMessage{
		Direction: "outgoing", SenderID: "seller-1", SenderName: "我", MessageType: "item",
		Content: `{"item_id":"1109568455133","title":"测试商品卡片标题","image_url":"https://img.example/card.jpg","price":"179"}`,
	})
	if itemQuote == nil || itemQuote.MessageType != "item" || itemQuote.ItemID != "1109568455133" || itemQuote.Content != "测试商品卡片标题" {
		t.Fatalf("unexpected item quote: %+v", itemQuote)
	}
	// imageQuote 验证图片引用保留类型与非敏感媒体地址且不填充 item_id。
	imageQuote := BuildChatMessageQuote("pnm-img", &ChatMessage{
		Direction: "incoming", SenderID: "buyer-1", SenderName: "买家", MessageType: "image", Content: "https://img.example/pic.jpg",
	})
	if imageQuote == nil || imageQuote.MessageType != "image" || imageQuote.Content != "https://img.example/pic.jpg" || imageQuote.ItemID != "" {
		t.Fatalf("unexpected image quote: %+v", imageQuote)
	}
	// missingQuote 验证本地无原消息时仅保留 message_id。
	missingQuote := BuildChatMessageQuote("pnm-missing", nil)
	if missingQuote == nil || missingQuote.MessageID != "pnm-missing" || missingQuote.Direction != "" || missingQuote.MessageType != "" {
		t.Fatalf("unexpected missing quote: %+v", missingQuote)
	}
}
