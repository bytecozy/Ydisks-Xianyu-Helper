package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"xianyu-go/internal/db"
)

// TestRecordIncomingResolvesQuoteRepliesFromRealProtocolShapes 验证实时 WS 路径解析引用我方文本、引用买家自己文本、引用非文本与无引用消息。
func TestRecordIncomingResolvesQuoteRepliesFromRealProtocolShapes(t *testing.T) {
	// store、cleanup 保存独立 SQLite 测试库及清理函数。
	store, cleanup := chatTestStore(t)
	defer cleanup()
	// service 保存真实仓储装配的聊天领域服务。
	service := New(store)
	// ctx 提供整个测试过程的上下文。
	ctx := context.Background()
	// owner 是 chatTestStore 预置的 account-1 所有者。
	owner, userErr := store.Users.GetByUsername(ctx, "owner")
	if userErr != nil {
		t.Fatalf("get owner: %v", userErr)
	}
	// accountID 和 selfUserID 是测试店铺账号标识和平台用户 ID。
	accountID, selfUserID := "account-1", "2201532626836"
	// chatID、buyerID、buyerName 是脱敏后的测试会话和买家身份。
	chatID, buyerID, buyerName := "70304902538", "3478498620", "买家甲"
	// events、cancel 保存实时 WS 事件订阅通道与释放函数。
	events, cancel, subErr := service.Subscribe(ctx, owner.ID)
	if subErr != nil {
		t.Fatalf("subscribe: %v", subErr)
	}
	defer cancel()

	// 1. 模拟本程序通过 API 发送我方文本消息（local-* 键）并绑定平台返回的 PNM ID。
	// outgoingDraft 是发送前创建的本地待发送记录。
	outgoingDraft, draftErr := service.CreateOutgoing(ctx, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName}, "HSR1979 还在，¥239。首充双倍用没用过我确认下，一会回你")
	if draftErr != nil {
		t.Fatalf("CreateOutgoing: %v", draftErr)
	}
	<-events // 消费本地创建事件。
	// outgoingSent 验证出站旁路把平台 PNM ID 绑定到 local-* 行。
	outgoingSent, sentErr := service.RecordOutgoingMessageWithMeta(ctx, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName}, outgoingDraft.MessageKey, "4479425483890.PNM", "", "text", outgoingDraft.Content, 1798807610658)
	if sentErr != nil || outgoingSent == nil || outgoingSent.PlatformMessageID != "4479425483890.PNM" {
		t.Fatalf("RecordOutgoingMessageWithMeta: msg=%+v err=%v", outgoingSent, sentErr)
	}
	<-events // 消费状态更新事件。

	// 2. 忠实还原 Web 实时 WS 帧：买家引用我方上面那条消息并回复「好了嗎」（Web 仅在 1.10.extJson 中写入 replyMessageId）。
	// quoteOurWebRaw 是 Web 客户端引用回复的真实协议结构摘录。
	quoteOurWebRaw := map[string]any{
		"1": map[string]any{
			"1": map[string]any{"1": buyerID + "@goofish"},
			"2": chatID + "@goofish",
			"3": "4469206347825.PNM",
			"5": float64(1798810033593),
			"6": map[string]any{"1": float64(101), "3": map[string]any{"2": "好了嗎", "5": `{"contentType":1,"text":{"text":"好了嗎"}}`}},
			"10": map[string]any{
				"_appVersion":     "1.0",
				"_platform":       "web",
				"extJson":         `{"quickReply":"1","replyMessageId":"4479425483890.PNM","messageId":"6de2f71a27224595a725967960d5727f","tag":"u"}`,
				"reminderContent": "好了嗎",
				"reminderTitle":   buyerName,
				"senderUserId":    buyerID,
			},
		},
	}
	// quoteOurStored 保存引用我方消息的入库结果。
	quoteOurStored, insertedOur, errOur := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "好了嗎", MessageID: "4469206347825.PNM", ObservedAt: 1798810033593, Raw: quoteOurWebRaw,
	})
	if errOur != nil || !insertedOur || quoteOurStored == nil || quoteOurStored.ReplyTo == nil {
		t.Fatalf("quote our message failed: stored=%+v inserted=%v err=%v", quoteOurStored, insertedOur, errOur)
	}
	if quoteOurStored.ReplyTo.MessageID != "4479425483890.PNM" || quoteOurStored.ReplyTo.Direction != "outgoing" || quoteOurStored.ReplyTo.SenderName != "我" || quoteOurStored.ReplyTo.MessageType != "text" || !strings.Contains(quoteOurStored.ReplyTo.Content, "HSR1979 还在") {
		t.Fatalf("quote our reply_to=%+v", quoteOurStored.ReplyTo)
	}
	// liveEvent 验证实时推送事件同步携带被引用我方消息快照。
	liveEvent := <-events
	if liveEvent.Type != "message.created" || liveEvent.Message == nil || liveEvent.Message.ReplyTo == nil || liveEvent.Message.ReplyTo.MessageID != "4479425483890.PNM" || liveEvent.Message.ReplyTo.Direction != "outgoing" {
		t.Fatalf("unexpected live WS event: %+v", liveEvent)
	}

	// 3. 买家发一条普通消息「GI8722」（无引用），再引用她自己这条消息回「上架」。
	// plainBuyerRaw 是普通无引用入站消息。
	plainBuyerRaw := map[string]any{
		"1": map[string]any{
			"2": chatID + "@goofish",
			"3": "4469220134340.PNM",
			"5": float64(1798810028402),
			"6": map[string]any{"1": float64(101), "3": map[string]any{"2": "GI8722", "5": `{"contentType":1,"text":{"text":"GI8722"}}`}},
			"10": map[string]any{
				"_platform":       "web",
				"extJson":         `{"quickReply":"1","messageId":"6120c046ebf344ee913fdab406ef0f93","tag":"u"}`,
				"reminderContent": "GI8722",
				"reminderTitle":   buyerName,
				"senderUserId":    buyerID,
			},
		},
	}
	// plainStored 保存普通无引用消息，断言 ReplyTo 严格为 nil。
	plainStored, _, plainErr := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "GI8722", MessageID: "4469220134340.PNM", ObservedAt: 1798810028402, Raw: plainBuyerRaw,
	})
	if plainErr != nil || plainStored == nil || plainStored.ReplyTo != nil {
		t.Fatalf("plain message must not have reply_to: msg=%+v err=%v", plainStored, plainErr)
	}
	<-events
	// plainBytes 验证无引用消息 JSON 不包含 reply_to 键。
	plainBytes, _ := json.Marshal(plainStored)
	if strings.Contains(string(plainBytes), "reply_to") {
		t.Fatalf("plain message JSON unexpectedly contains reply_to: %s", string(plainBytes))
	}

	// quoteSelfRaw 忠实还原买家引用自己消息的 iOS 实时帧（1.10 顶层与 extJson 均带 replyMessageId）。
	quoteSelfRaw := map[string]any{
		"1": map[string]any{
			"2": chatID + "@goofish",
			"3": "4479519169246.PNM",
			"5": float64(1798810244753),
			"6": map[string]any{"1": float64(101), "3": map[string]any{"2": "上架", "5": `{"atUsers":[],"contentType":1,"text":{"text":"上架"}}`}},
			"10": map[string]any{
				"_platform":       "ios",
				"replyMessageId":  "4469220134340.PNM",
				"extJson":         `{"quickReply":"1","replyMessageId":"4469220134340.PNM","messageId":"81af8f4f05fd4979844cc74b47429568","tag":"u"}`,
				"reminderContent": "上架",
				"reminderTitle":   buyerName,
				"senderUserId":    buyerID,
			},
		},
	}
	// quoteSelfStored 保存买家引用自己文本的入库结果。
	quoteSelfStored, _, errSelf := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "上架", MessageID: "4479519169246.PNM", ObservedAt: 1798810244753, Raw: quoteSelfRaw,
	})
	if errSelf != nil || quoteSelfStored == nil || quoteSelfStored.ReplyTo == nil {
		t.Fatalf("quote self failed: msg=%+v err=%v", quoteSelfStored, errSelf)
	}
	if quoteSelfStored.ReplyTo.MessageID != "4469220134340.PNM" || quoteSelfStored.ReplyTo.Direction != "incoming" || quoteSelfStored.ReplyTo.SenderID != buyerID || quoteSelfStored.ReplyTo.SenderName != buyerName || quoteSelfStored.ReplyTo.Content != "GI8722" {
		t.Fatalf("quote self reply_to=%+v", quoteSelfStored.ReplyTo)
	}
	<-events

	// 4. 买家发送图片、我方发送商品卡片，随后买家分别引用非文本消息。
	// imgRaw 模拟买家发送的 contentType=2 图片消息。
	imgRaw := map[string]any{
		"1": map[string]any{
			"2":  chatID + "@goofish",
			"3":  "4479519169300.PNM",
			"5":  float64(1798810300000),
			"6":  map[string]any{"1": float64(101), "3": map[string]any{"5": `{"contentType":2,"image":{"url":"https://img.example/buyer-shot.png"}}`}},
			"10": map[string]any{"_platform": "ios", "reminderContent": "[图片]", "reminderTitle": buyerName, "senderUserId": buyerID},
		},
	}
	// imgErr 保存买家图片入库结果。
	if _, _, imgErr := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "[图片]", MessageID: "4479519169300.PNM", ObservedAt: 1798810300000, Raw: imgRaw,
	}); imgErr != nil {
		t.Fatalf("save buyer image: %v", imgErr)
	}
	<-events
	// quoteImageRaw 模拟买家引用图片消息。
	quoteImageRaw := map[string]any{
		"1": map[string]any{
			"2":  chatID + "@goofish",
			"3":  "4479519169301.PNM",
			"5":  float64(1798810301000),
			"6":  map[string]any{"1": float64(101), "3": map[string]any{"5": `{"contentType":1,"text":{"text":"看这张图"}}`}},
			"10": map[string]any{"_platform": "web", "extJson": `{"replyMessageId":"4479519169300.PNM"}`, "reminderContent": "看这张图", "reminderTitle": buyerName, "senderUserId": buyerID},
		},
	}
	// quoteImgStored 保存引用图片消息的结果。
	quoteImgStored, _, errQuoteImg := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "看这张图", MessageID: "4479519169301.PNM", ObservedAt: 1798810301000, Raw: quoteImageRaw,
	})
	if errQuoteImg != nil || quoteImgStored.ReplyTo == nil || quoteImgStored.ReplyTo.MessageType != "image" || quoteImgStored.ReplyTo.MessageID != "4479519169300.PNM" || quoteImgStored.ReplyTo.Content != "https://img.example/buyer-shot.png" {
		t.Fatalf("quote image reply_to=%+v err=%v", quoteImgStored.ReplyTo, errQuoteImg)
	}
	<-events

	// cardDraft 模拟我方通过 API 发送商品卡片并绑定平台 PNM ID。
	cardDraft, cardErr := service.CreateOutgoingMedia(ctx, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID}, "item", `{"item_id":"1109568455133","title":"测试商品卡片","image_url":"https://img.example/card.jpg","price":"179"}`)
	if cardErr != nil {
		t.Fatalf("CreateOutgoingMedia item: %v", cardErr)
	}
	<-events
	// bindCardErr 保存商品卡片绑定平台消息 ID 的持久化错误。
	if _, bindCardErr := service.RecordOutgoingMessageWithMeta(ctx, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID}, cardDraft.MessageKey, "4479519169310.PNM", "", "item", cardDraft.Content, 1798810310000); bindCardErr != nil {
		t.Fatalf("bind card platform id: %v", bindCardErr)
	}
	<-events
	// quoteCardRaw 模拟买家引用我方发出的商品卡片。
	quoteCardRaw := map[string]any{
		"1": map[string]any{
			"2":  chatID + "@goofish",
			"3":  "4479519169311.PNM",
			"5":  float64(1798810311000),
			"6":  map[string]any{"1": float64(101), "3": map[string]any{"5": `{"contentType":1,"text":{"text":"就是这个链接"}}`}},
			"10": map[string]any{"_platform": "web", "extJson": `{"replyMessageId":"4479519169310.PNM"}`, "reminderContent": "就是这个链接", "reminderTitle": buyerName, "senderUserId": buyerID},
		},
	}
	// quoteCardStored 保存引用商品卡片的结果，必须带出 message_type=item、item_id 与商品标题。
	quoteCardStored, _, errQuoteCard := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: "就是这个链接", MessageID: "4479519169311.PNM", ObservedAt: 1798810311000, Raw: quoteCardRaw,
	})
	if errQuoteCard != nil || quoteCardStored.ReplyTo == nil || quoteCardStored.ReplyTo.MessageType != "item" || quoteCardStored.ReplyTo.ItemID != "1109568455133" || quoteCardStored.ReplyTo.Direction != "outgoing" || quoteCardStored.ReplyTo.Content != "测试商品卡片" {
		t.Fatalf("quote item card reply_to=%+v err=%v", quoteCardStored.ReplyTo, errQuoteCard)
	}
	<-events

	// 5. 防伪造校验：买家正文里手打 {"replyMessageId":"..."} 绝不能触发引用回复。
	// forgedText 是买家企图注入引用元数据的伪造正文。
	forgedText := `{"replyMessageId":"4479425483890.PNM"}`
	// forgedRaw 仅在正文出现 replyMessageId，协议扩展 1.10 中不存在该键。
	forgedRaw := map[string]any{
		"1": map[string]any{
			"2":  chatID + "@goofish",
			"3":  "4479519169399.PNM",
			"5":  float64(1798810399000),
			"6":  map[string]any{"1": float64(101), "3": map[string]any{"2": forgedText, "5": `{"contentType":1,"text":{"text":"{\"replyMessageId\":\"4479425483890.PNM\"}"}}`}},
			"10": map[string]any{"_platform": "web", "extJson": `{"quickReply":"1","tag":"u"}`, "reminderContent": forgedText, "reminderTitle": buyerName, "senderUserId": buyerID},
		},
	}
	// forgedStored 验证伪造正文不会产生 ReplyTo。
	forgedStored, _, forgedErr := service.RecordIncoming(ctx, Incoming{
		AccountID: accountID, AccountUserID: selfUserID, ChatID: chatID, BuyerID: buyerID, BuyerName: buyerName,
		Text: forgedText, MessageID: "4479519169399.PNM", ObservedAt: 1798810399000, Raw: forgedRaw,
	})
	if forgedErr != nil || forgedStored == nil || forgedStored.ReplyTo != nil {
		t.Fatalf("forged text must not produce reply_to: msg=%+v err=%v", forgedStored, forgedErr)
	}
}

// TestRecordHistoryPageParsesAndBackfillsQuoteReplies 验证历史 userMessageModels 路径解析引用回复并能回填升级前已落库的旧消息。
func TestRecordHistoryPageParsesAndBackfillsQuoteReplies(t *testing.T) {
	// store、cleanup 保存独立 SQLite 测试库及清理函数。
	store, cleanup := chatTestStore(t)
	defer cleanup()
	// service 保存真实仓储装配的聊天领域服务。
	service := New(store)
	// ctx 提供整个测试过程的上下文。
	ctx := context.Background()
	// accountID 和 myID 是测试店铺账号标识和平台用户 ID。
	accountID, myID := "account-1", "2201532626836"
	// chatID 和 buyerID 是历史同步目标会话与买家 ID。
	chatID, buyerID := "70304902538", "3478498620"
	// encodeData 将内层消息 JSON 编码为官方 custom.data 使用的 Base64 字符串。
	encodeData := func(rawJSON string) string {
		return base64.StdEncoding.EncodeToString([]byte(rawJSON))
	}

	// 预先写入一条旧版已入库但尚未存 reply_to 的引用回复，验证历史拉取会自动回填引用快照。
	if _, _, seedErr := store.Chats.SaveMessage(ctx, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲"}, db.ChatMessage{
		MessageKey: "4469206347825.PNM", Direction: "incoming", SenderID: buyerID, SenderName: "买家甲",
		MessageType: "text", Content: "好了嗎", Status: "received", SentAt: 1798810033593,
	}, false); seedErr != nil {
		t.Fatalf("seed legacy message without quote: %v", seedErr)
	}

	// body 按闲鱼官方接口顺序（最新在前）构造历史分页载荷：涵盖引用我方文本、引用买家自己文本、引用图片与普通消息。
	body := map[string]any{
		"hasMore":    false,
		"nextCursor": float64(0),
		"userMessageModels": []any{
			// 4. 买家引用图片（iOS 载荷：顶层 replyMessageId + extJson.replyMessageId）。
			map[string]any{
				"message": map[string]any{
					"messageId": "4479519169301.PNM",
					"createAt":  float64(1798810301000),
					"extension": map[string]any{
						"_platform":      "ios",
						"senderUserId":   buyerID + "@goofish",
						"reminderTitle":  "买家甲",
						"replyMessageId": "4479519169300.PNM",
						"extJson":        `{"quickReply":"1","replyMessageId":"4479519169300.PNM","tag":"u"}`,
					},
					"content": map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":1,"text":{"text":"看这张图"}}`)}},
				},
			},
			// 3. 买家发出的图片消息。
			map[string]any{
				"message": map[string]any{
					"messageId": "4479519169300.PNM",
					"createAt":  float64(1798810300000),
					"extension": map[string]any{"senderUserId": buyerID + "@goofish", "reminderTitle": "买家甲"},
					"content":   map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":2,"image":{"pics":[{"url":"https://img.example/hist-shot.jpg"}]}}`)}},
				},
			},
			// 2. 买家引用自己文本（Web 载荷：仅 extJson.replyMessageId）。
			map[string]any{
				"message": map[string]any{
					"messageId": "4479519169246.PNM",
					"createAt":  float64(1798810244753),
					"extension": map[string]any{
						"_platform":     "web",
						"senderUserId":  buyerID + "@goofish",
						"reminderTitle": "买家甲",
						"extJson":       `{"quickReply":"1","replyMessageId":"4469220134340.PNM","tag":"u"}`,
					},
					"content": map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":1,"text":{"text":"上架"}}`)}},
				},
			},
			// 1. 买家引用我方文本（升级前已入库但无 reply_to，此处验证回填）。
			map[string]any{
				"message": map[string]any{
					"messageId": "4469206347825.PNM",
					"createAt":  float64(1798810033593),
					"extension": map[string]any{
						"_platform":     "web",
						"senderUserId":  buyerID + "@goofish",
						"reminderTitle": "买家甲",
						"extJson":       `{"quickReply":"1","replyMessageId":"4479425483890.PNM","tag":"u"}`,
					},
					"content": map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":1,"text":{"text":"好了嗎"}}`)}},
				},
			},
			// 0b. 买家自己的原消息（无引用）。
			map[string]any{
				"message": map[string]any{
					"messageId": "4469220134340.PNM",
					"createAt":  float64(1798810028402),
					"extension": map[string]any{"senderUserId": buyerID + "@goofish", "reminderTitle": "买家甲"},
					"content":   map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":1,"text":{"text":"GI8722"}}`)}},
				},
			},
			// 0a. 我方原消息（无引用）。
			map[string]any{
				"message": map[string]any{
					"messageId": "4479425483890.PNM",
					"createAt":  float64(1798807610681),
					"extension": map[string]any{"senderUserId": myID + "@goofish", "reminderTitle": "测试店铺"},
					"content":   map[string]any{"custom": map[string]any{"data": encodeData(`{"contentType":1,"text":{"text":"HSR1979 还在，¥239。首充双倍用没用过我确认下，一会回你"}}`)}},
				},
			},
		},
	}

	// page、histErr 保存历史同步解析与入库结果。
	page, histErr := service.RecordHistoryPage(ctx, accountID, chatID, myID, db.ChatSession{CookieID: accountID, ChatID: chatID, BuyerID: buyerID, BuyerName: "买家甲"}, body)
	if histErr != nil {
		t.Fatalf("RecordHistoryPage: %v", histErr)
	}
	if len(page.Messages) != 6 {
		t.Fatalf("page.Messages len=%d, want 6", len(page.Messages))
	}
	// byKey 按消息键索引结果便于逐条精确断言。
	byKey := make(map[string]db.ChatMessage, len(page.Messages))
	// msg 表示当前历史分页返回的单条消息。
	for _, msg := range page.Messages {
		byKey[msg.MessageKey] = msg
	}
	if byKey["4479425483890.PNM"].ReplyTo != nil || byKey["4469220134340.PNM"].ReplyTo != nil {
		t.Fatal("non-quote history messages must have nil ReplyTo")
	}
	// backfilled 是升级前已存在的「好了嗎」，历史同步必须回填其引用我方消息的完整快照。
	backfilled := byKey["4469206347825.PNM"]
	if backfilled.ReplyTo == nil || backfilled.ReplyTo.MessageID != "4479425483890.PNM" || backfilled.ReplyTo.Direction != "outgoing" || backfilled.ReplyTo.SenderID != myID || !strings.Contains(backfilled.ReplyTo.Content, "HSR1979 还在") {
		t.Fatalf("backfilled reply_to mismatch: %+v", backfilled.ReplyTo)
	}
	// selfQuoted 是买家引用自己「GI8722」的「上架」。
	selfQuoted := byKey["4479519169246.PNM"]
	if selfQuoted.ReplyTo == nil || selfQuoted.ReplyTo.MessageID != "4469220134340.PNM" || selfQuoted.ReplyTo.Direction != "incoming" || selfQuoted.ReplyTo.SenderID != buyerID || selfQuoted.ReplyTo.Content != "GI8722" {
		t.Fatalf("self-quoted history reply_to mismatch: %+v", selfQuoted.ReplyTo)
	}
	// imgQuoted 是买家引用图片消息的回复。
	imgQuoted := byKey["4479519169301.PNM"]
	if imgQuoted.ReplyTo == nil || imgQuoted.ReplyTo.MessageID != "4479519169300.PNM" || imgQuoted.ReplyTo.MessageType != "image" || imgQuoted.ReplyTo.Content != "https://img.example/hist-shot.jpg" {
		t.Fatalf("image-quoted history reply_to mismatch: %+v", imgQuoted.ReplyTo)
	}
}
