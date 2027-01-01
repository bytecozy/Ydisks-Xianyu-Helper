package server

import (
	"strings"

	chatapp "xianyu-go/internal/application/chat"
)

// chatMessageQuoteDTO 是聊天引用回复中被引用消息对外暴露的具名 DTO。
type chatMessageQuoteDTO struct {
	// MessageID 是被引用消息的平台消息标识（通常为 *.PNM）。
	MessageID string `json:"message_id"`
	// Direction 是被引用消息的方向（incoming 表示对方，outgoing 表示我方）；未命中原消息时省略。
	Direction string `json:"direction,omitempty"`
	// SenderID 是被引用消息发送方的平台用户标识；未命中原消息时省略。
	SenderID string `json:"sender_id,omitempty"`
	// SenderName 是被引用消息发送方的展示名称；未命中原消息时省略。
	SenderName string `json:"sender_name,omitempty"`
	// MessageType 是被引用消息的内容类型；未命中原消息时省略。
	MessageType string `json:"message_type,omitempty"`
	// Content 是被引用消息的原文或非文本摘要（文本及商品标题会按上限截断）；未命中原消息时省略。
	Content string `json:"content,omitempty"`
	// ItemID 是被引用商品卡片的商品标识；非商品卡片或缺失时省略。
	ItemID string `json:"item_id,omitempty"`
}

// newChatMessageQuoteDTOFromApplication 将应用层引用摘要转换为 HTTP/WS 具名 DTO。
func newChatMessageQuoteDTOFromApplication(quote *chatapp.MessageQuote) *chatMessageQuoteDTO {
	if quote == nil || strings.TrimSpace(quote.MessageID) == "" {
		return nil
	}
	return &chatMessageQuoteDTO{
		MessageID:   quote.MessageID,
		Direction:   quote.Direction,
		SenderID:    quote.SenderID,
		SenderName:  quote.SenderName,
		MessageType: quote.MessageType,
		Content:     quote.Content,
		ItemID:      quote.ItemID,
	}
}
