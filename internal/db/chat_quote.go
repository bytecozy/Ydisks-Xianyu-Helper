package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// maxQuoteTextRunes 限制文本或商品卡片标题类引用快照的最大字符数，防止超长消息放大载荷。
const maxQuoteTextRunes = 200

// maxQuoteContentRunes 限制媒体地址等引用正文的最大字符数，确保跨方言列长安全。
const maxQuoteContentRunes = 1000

// ChatMessageQuote 描述引用回复中被引用消息的非敏感摘要。
// 普通消息该字段为空指针并在 JSON 中省略，以保持无引用消息既有契约不变。
type ChatMessageQuote struct {
	// MessageID 是被引用消息的平台消息标识（如 *.PNM），只要识别到引用回复就会保留。
	MessageID string `json:"message_id"`
	// Direction 是被引用消息在当前账号视角下的方向（incoming 表示对方，outgoing 表示我方）；未命中原消息时省略。
	Direction string `json:"direction,omitempty"`
	// SenderID 是被引用消息发送方的平台用户标识；未命中原消息时省略。
	SenderID string `json:"sender_id,omitempty"`
	// SenderName 是被引用消息发送方的展示名称；未命中原消息时省略。
	SenderName string `json:"sender_name,omitempty"`
	// MessageType 是被引用消息的内容类型（text、image、video、audio、item、system）；未命中原消息时省略。
	MessageType string `json:"message_type,omitempty"`
	// Content 是被引用消息的原文或非文本摘要（纯文本及商品标题按字符上限截断）；未命中原消息时省略。
	Content string `json:"content,omitempty"`
	// ItemID 是被引用商品卡片（message_type=item）的商品标识；非商品卡片或缺失时省略。
	ItemID string `json:"item_id,omitempty"`
}

// quoteColumns 是读写 chat_messages 表中 7 个引用字段时的行内扫描载体。
type quoteColumns struct {
	// messageID 保存被引用消息的平台消息标识。
	messageID string
	// direction 保存被引用消息的方向。
	direction string
	// senderID 保存被引用消息发送方标识。
	senderID string
	// senderName 保存被引用消息发送方展示名。
	senderName string
	// messageType 保存被引用消息的内容类型。
	messageType string
	// content 保存被引用消息的截断原文或非文本摘要。
	content string
	// itemID 保存被引用商品卡片的商品标识。
	itemID string
}

// toQuote 将数据库列载体转换为可选的 ChatMessageQuote；缺少 message_id 时返回 nil。
func (c quoteColumns) toQuote() *ChatMessageQuote {
	// messageID 保存去除首尾空白后的被引用消息平台标识。
	messageID := strings.TrimSpace(c.messageID)
	if messageID == "" {
		return nil
	}
	return &ChatMessageQuote{
		MessageID:   messageID,
		Direction:   strings.TrimSpace(c.direction),
		SenderID:    strings.TrimSpace(c.senderID),
		SenderName:  strings.TrimSpace(c.senderName),
		MessageType: strings.TrimSpace(c.messageType),
		Content:     strings.TrimSpace(c.content),
		ItemID:      strings.TrimSpace(c.itemID),
	}
}

// quoteColumnsFromModel 将可选的引用模型展开为数据库写入列值，nil 时全部返回空串。
func quoteColumnsFromModel(quote *ChatMessageQuote) quoteColumns {
	if quote == nil {
		return quoteColumns{}
	}
	// messageID 保存去除首尾空白后的被引用平台消息标识；空值表示非引用消息。
	messageID := strings.TrimSpace(quote.MessageID)
	if messageID == "" {
		return quoteColumns{}
	}
	return quoteColumns{
		messageID:   truncateRunes(messageID, 191, false),
		direction:   truncateRunes(strings.TrimSpace(quote.Direction), 16, false),
		senderID:    truncateRunes(strings.TrimSpace(quote.SenderID), 191, false),
		senderName:  truncateRunes(strings.TrimSpace(quote.SenderName), 255, false),
		messageType: truncateRunes(strings.TrimSpace(quote.MessageType), 24, false),
		content:     truncateRunes(strings.TrimSpace(quote.Content), maxQuoteContentRunes, false),
		itemID:      truncateRunes(strings.TrimSpace(quote.ItemID), 191, false),
	}
}

// BuildChatMessageQuote 根据目标消息构建被引用消息的非敏感快照。
// replyToID 是协议中声明的被引用平台消息 ID；target 为 nil 时仅保留 MessageID。
func BuildChatMessageQuote(replyToID string, target *ChatMessage) *ChatMessageQuote {
	// normalizedID 保存清理空白后的被引用平台消息 ID。
	normalizedID := strings.TrimSpace(replyToID)
	if normalizedID == "" {
		return nil
	}
	// quote 保存最终返回给持久化层与契约层的引用快照。
	quote := &ChatMessageQuote{MessageID: normalizedID}
	if target == nil {
		return quote
	}
	quote.Direction = strings.TrimSpace(target.Direction)
	quote.SenderID = strings.TrimSpace(target.SenderID)
	quote.SenderName = strings.TrimSpace(target.SenderName)
	quote.MessageType = strings.TrimSpace(target.MessageType)
	// trimmedContent 保存去除外围空白的原消息正文或媒体载荷。
	trimmedContent := strings.TrimSpace(target.Content)
	switch quote.MessageType {
	case "item":
		// itemID 和 itemTitle 保存从规范商品卡片 JSON 中提取的商品标识与标题。
		itemID, itemTitle := parseQuotedItemCard(trimmedContent)
		quote.ItemID = itemID
		if itemTitle != "" {
			quote.Content = truncateRunes(itemTitle, maxQuoteTextRunes, true)
		} else {
			quote.Content = truncateRunes(trimmedContent, maxQuoteTextRunes, true)
		}
	case "text", "system":
		quote.Content = truncateRunes(trimmedContent, maxQuoteTextRunes, true)
	default:
		quote.Content = truncateRunes(trimmedContent, maxQuoteContentRunes, false)
	}
	return quote
}

// parseQuotedItemCard 从规范化商品卡片 JSON 中提取非敏感的商品 ID 与标题。
func parseQuotedItemCard(content string) (string, string) {
	if content == "" {
		return "", ""
	}
	// payload 保存商品卡片 JSON 的最小读取结构。
	var payload struct {
		// ItemID 是平台商品标识。
		ItemID string `json:"item_id"`
		// Title 是商品展示标题。
		Title string `json:"title"`
	}
	// unmarshalErr 表示原消息正文并非合法商品卡片 JSON，此时回退为空值。
	if unmarshalErr := json.Unmarshal([]byte(content), &payload); unmarshalErr != nil {
		return "", ""
	}
	return strings.TrimSpace(payload.ItemID), strings.TrimSpace(payload.Title)
}

// truncateRunes 按 Unicode 字符数截断文本；withEllipsis 为 true 且发生截断时追加省略号。
func truncateRunes(text string, limit int, withEllipsis bool) string {
	if limit <= 0 || text == "" {
		return ""
	}
	// runes 保存按完整字符拆分后的切片，避免截断多字节 UTF-8 字符。
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if withEllipsis {
		return string(runes[:limit]) + "…"
	}
	return string(runes[:limit])
}

// FindMessageByPlatformID 按账号、会话与平台消息 ID（匹配 message_key 或 platform_message_id）查找被引用消息。
// 未找到匹配记录时返回 ErrNotFound，不读取任何账号凭证。
func (s *ChatStore) FindMessageByPlatformID(ctx context.Context, cookieID, chatID, platformID string) (*ChatMessage, error) {
	if s == nil || s.DB == nil {
		return nil, errors.New("聊天存储未初始化")
	}
	// accountID、conversationID、targetID 保存去除空白后的精确查询条件。
	accountID, conversationID, targetID := strings.TrimSpace(cookieID), strings.TrimSpace(chatID), strings.TrimSpace(platformID)
	if accountID == "" || conversationID == "" || targetID == "" {
		return nil, ErrNotFound
	}
	// message 保存命中记录的非敏感消息字段；quote 保存该消息自身的引用列。
	var message ChatMessage
	// quote 保存数据库扫描出的可选引用列值。
	var quote quoteColumns
	// queryErr 保存按 message_key 或 platform_message_id 查询单条消息的错误。
	queryErr := s.DB.QueryRowContext(ctx, `SELECT id,cookie_id,chat_id,message_key,platform_message_id,direction,sender_id,sender_name,message_type,content,media_duration,status,read_status,read_at,sent_at,
		reply_to_message_id,reply_to_direction,reply_to_sender_id,reply_to_sender_name,reply_to_message_type,reply_to_content,reply_to_item_id
		FROM chat_messages
		WHERE cookie_id=? AND chat_id=? AND (message_key=? OR (platform_message_id<>'' AND platform_message_id=?))
		ORDER BY id DESC LIMIT 1`, accountID, conversationID, targetID, targetID).Scan(
		&message.ID, &message.CookieID, &message.ChatID, &message.MessageKey, &message.PlatformMessageID,
		&message.Direction, &message.SenderID, &message.SenderName, &message.MessageType, &message.Content,
		&message.MediaDuration, &message.Status, &message.ReadStatus, &message.ReadAt, &message.SentAt,
		&quote.messageID, &quote.direction, &quote.senderID, &quote.senderName, &quote.messageType, &quote.content, &quote.itemID,
	)
	if errors.Is(queryErr, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if queryErr != nil {
		return nil, queryErr
	}
	message.ReplyTo = quote.toQuote()
	return &message, nil
}

// BindPlatformMessageID 将发送成功后平台返回的 PNM 消息 ID 绑定到本地消息键（如 local-*），保持幂等且不覆盖已有值。
func (s *ChatStore) BindPlatformMessageID(ctx context.Context, cookieID, messageKey, platformMessageID string) error {
	if s == nil || s.DB == nil {
		return errors.New("聊天存储未初始化")
	}
	// accountID、key、platformID 保存去除空白后的绑定参数。
	accountID, key, platformID := strings.TrimSpace(cookieID), strings.TrimSpace(messageKey), strings.TrimSpace(platformMessageID)
	if accountID == "" || key == "" || platformID == "" {
		return nil
	}
	// updateErr 保存回写平台消息标识时的数据库错误。
	_, updateErr := s.DB.ExecContext(ctx, `UPDATE chat_messages SET platform_message_id=?
		WHERE cookie_id=? AND message_key=? AND platform_message_id=''`,
		truncateRunes(platformID, 191, false), accountID, key)
	return updateErr
}

// UpdateMessageQuote 将解析补全后的引用回复快照回写到既有聊天消息行。
func (s *ChatStore) UpdateMessageQuote(ctx context.Context, cookieID, key string, quote *ChatMessageQuote) error {
	if s == nil || s.DB == nil {
		return errors.New("聊天存储未初始化")
	}
	// cols 保存序列化后用于三方言一致写入的引用列值。
	cols := quoteColumnsFromModel(quote)
	if cols.messageID == "" {
		return nil
	}
	// updateErr 保存更新引用回复快照列时的数据库错误。
	_, updateErr := s.DB.ExecContext(ctx, `UPDATE chat_messages SET
		reply_to_message_id=?,reply_to_direction=?,reply_to_sender_id=?,reply_to_sender_name=?,reply_to_message_type=?,reply_to_content=?,reply_to_item_id=?
		WHERE cookie_id=? AND message_key=?`,
		cols.messageID, cols.direction, cols.senderID, cols.senderName, cols.messageType, cols.content, cols.itemID,
		strings.TrimSpace(cookieID), strings.TrimSpace(key))
	return updateErr
}

// hydrateUnresolvedQuotes 在读取消息页时，为仅保存了 reply_to_message_id 但尚未命中原消息的引用记录补齐内存快照。
// 当消息页中没有待补齐的引用时直接返回，不产生任何额外数据库查询。
func (s *ChatStore) hydrateUnresolvedQuotes(ctx context.Context, cookieID, chatID string, messages []ChatMessage) error {
	// missing 保存当前页中仍缺少类型快照的被引用平台消息 ID 列表。
	missing := make([]string, 0)
	// seen 避免对同一个被引用消息 ID 重复查询。
	seen := make(map[string]struct{})
	// index 遍历消息页，收集仍待解析的引用目标 ID。
	for index := range messages {
		// replyTo 保存当前消息的可选引用对象。
		replyTo := messages[index].ReplyTo
		if replyTo == nil || replyTo.MessageID == "" || replyTo.MessageType != "" {
			continue
		}
		// exists 表示该目标 ID 是否已在本次补齐清单中登记。
		if _, exists := seen[replyTo.MessageID]; exists {
			continue
		}
		seen[replyTo.MessageID] = struct{}{}
		missing = append(missing, replyTo.MessageID)
	}
	if len(missing) == 0 {
		return nil
	}
	// resolved 保存已查到的目标消息，键为平台消息 ID。
	resolved := make(map[string]*ChatMessage, len(missing))
	// targetID 遍历待补齐的被引用消息 ID 并按同账号同会话精确查询。
	for _, targetID := range missing {
		// target、lookupErr 保存单次精确查询命中的原消息及错误。
		target, lookupErr := s.FindMessageByPlatformID(ctx, cookieID, chatID, targetID)
		if errors.Is(lookupErr, ErrNotFound) {
			continue
		}
		if lookupErr != nil {
			return lookupErr
		}
		resolved[targetID] = target
	}
	if len(resolved) == 0 {
		return nil
	}
	// index 回填命中的引用快照到当前消息页切片中。
	for index := range messages {
		// replyTo 保存当前消息的可选引用对象。
		replyTo := messages[index].ReplyTo
		if replyTo == nil || replyTo.MessageID == "" || replyTo.MessageType != "" {
			continue
		}
		// target、ok 保存本次查询命中的原消息及其存在性。
		if target, ok := resolved[replyTo.MessageID]; ok {
			messages[index].ReplyTo = BuildChatMessageQuote(replyTo.MessageID, target)
		}
	}
	return nil
}
