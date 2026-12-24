package engine

import (
	"strings"

	"xianyu-go/internal/xianyu/protocol"
)

// extractRefundSystemNotice 提取闲鱼实时流中的退款/交易关闭系统卡片（contentType=14/26），
// 仅用于落库并向 chat/ws 广播 system 消息，不进入自动回复防抖链。
func extractRefundSystemNotice(decrypted map[string]any, accountID, cookieStr string) *ChatMessage {
	// m1、ok 保存解密后的顶层消息体节点及其类型断言结果。
	m1, ok := decrypted["1"].(map[string]any)
	if !ok {
		return nil
	}
	// m10 保存消息扩展元数据节点。
	m10, _ := m1["10"].(map[string]any)
	if m10 == nil {
		return nil
	}
	if strings.TrimSuffix(strings.TrimSpace(toString(m10["senderUserId"])), "@goofish") == "1400" {
		return nil
	}
	// sessionType 是会话类型标识，仅处理普通买卖双方会话。
	if sessionType := strings.TrimSpace(toString(m10["sessionType"])); sessionType != "" && sessionType != "1" {
		return nil
	}
	// contentType 是卡片内容类型编码，仅处理退款/交易关闭系统卡片。
	contentType := messageContentType(m1, m10)
	if contentType != "14" && contentType != "26" {
		return nil
	}
	// reminder 是平台推送的系统提示摘要文案。
	reminder := strings.TrimSpace(toString(m10["reminderContent"]))
	if reminder == "" || (!strings.Contains(reminder, "退款") && !strings.Contains(reminder, "交易关闭")) {
		return nil
	}
	// chatID 是去掉平台后缀后的会话标识。
	chatID := toString(m1["2"])
	// i 是会话标识中 @ 分隔符的位置。
	if i := strings.Index(chatID, "@"); i >= 0 {
		chatID = chatID[:i]
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	// reminderURL 保存系统卡片关联的业务跳转地址。
	reminderURL, _ := m10["reminderUrl"].(string)
	// selfID 保存当前账号自身的平台 UID，用于区分对端买家身份。
	selfID := protocol.TransCookies(cookieStr)["unb"]
	// senderUserID 是解析出的发送方或对端买家标识。
	senderUserID := extractChatSenderUserIDFromMaps(m1, m10)
	if senderUserID == "" || isSelfUserID(senderUserID, selfID) {
		senderUserID = extractChatPeerUserID(reminderURL, selfID)
	}
	// senderName 是卡片展示用的发送方昵称或标题。
	senderName, _ := m10["senderNick"].(string)
	if strings.TrimSpace(senderName) == "" {
		senderName, _ = m10["reminderTitle"].(string)
	}
	return &ChatMessage{
		AccountID:    accountID,
		CookieStr:    cookieStr,
		ChatID:       chatID,
		SenderUserID: senderUserID,
		SenderName:   senderName,
		Text:         reminder,
		MessageID:    extractMessageID(decrypted),
		ItemID:       extractItemID(reminderURL),
		Raw:          decrypted,
	}
}
