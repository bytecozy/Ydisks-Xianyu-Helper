package chat

import (
	"context"
	"errors"
	"strings"

	"xianyu-go/internal/db"
)

// messageQuoteRepository 是生产聊天仓储提供的引用回复查找、绑定与补齐能力；轻量测试替身可以不实现。
type messageQuoteRepository interface {
	// FindMessageByPlatformID 按账号、会话与平台消息 ID（message_key 或 platform_message_id）读取被引用消息。
	FindMessageByPlatformID(ctx context.Context, cookieID, chatID, platformID string) (*db.ChatMessage, error)
	// BindPlatformMessageID 为既有本地出站消息键记录平台返回的 PNM 消息 ID。
	BindPlatformMessageID(ctx context.Context, cookieID, messageKey, platformMessageID string) error
	// UpdateMessageQuote 将补齐后的引用快照写回既有消息行。
	UpdateMessageQuote(ctx context.Context, cookieID, key string, quote *db.ChatMessageQuote) error
}

// extractLiveReplyMessageID 从解密后的实时 WS 信封提取被引用消息的平台 ID。
// 仅检查协议元数据 1.10 / extension 及其 extJson，严禁扫描买家自由填写的正文字段，避免伪造引用。
func extractLiveReplyMessageID(raw map[string]any) string {
	if len(raw) == 0 {
		return ""
	}
	// envelope 保存实时 WS 帧的 1 号消息主体。
	if envelope := mapValue(raw["1"]); len(envelope) > 0 {
		// liveExt 保存 1.10 消息扩展元数据。
		if liveExt := mapValue(envelope["10"]); len(liveExt) > 0 {
			// id 保存实时扩展中声明的被引用平台消息 ID。
			if id := extractReplyMessageIDFromExtension(liveExt); id != "" {
				return id
			}
		}
	}
	// messageExt 兼容已解包的消息对象中直接携带 extension 的场景。
	if messageExt := mapValue(raw["extension"]); len(messageExt) > 0 {
		return extractReplyMessageIDFromExtension(messageExt)
	}
	return ""
}

// extractReplyMessageIDFromExtension 从消息扩展元数据提取闲鱼引用回复的 replyMessageId。
// iOS 客户端同时写入 extension.replyMessageId 与 extension.extJson.replyMessageId，Web 客户端仅写入 extJson.replyMessageId。
func extractReplyMessageIDFromExtension(extension map[string]any) string {
	if len(extension) == 0 {
		return ""
	}
	// directID 保存扩展顶层直接声明的被引用消息 ID。
	if directID := cleanNilString(extension["replyMessageId"]); directID != "" {
		return directID
	}
	// extJSON 保存解析后的 extJson 对象。
	extJSON := mapValue(extension["extJson"])
	if len(extJSON) == 0 {
		return ""
	}
	return cleanNilString(extJSON["replyMessageId"])
}

// resolveReplyQuote 按同账号同会话查询被引用消息并构建非敏感引用快照。
// 本地尚未存有被引用消息或查询失败时仍保留 MessageID，确保引用关系不丢失。
func (s *Service) resolveReplyQuote(ctx context.Context, accountID, chatID, replyToID string) *db.ChatMessageQuote {
	// normalizedID 保存清理空白后的被引用平台消息 ID。
	normalizedID := strings.TrimSpace(replyToID)
	if normalizedID == "" {
		return nil
	}
	if s == nil || s.repository == nil {
		return db.BuildChatMessageQuote(normalizedID, nil)
	}
	// quoteRepo、supported 判断当前仓储是否支持按平台消息 ID 查找被引用消息。
	quoteRepo, supported := s.repository.(messageQuoteRepository)
	if !supported {
		return db.BuildChatMessageQuote(normalizedID, nil)
	}
	// target、lookupErr 保存本地查询命中的原消息及错误；未命中时降级为仅携带 message_id。
	target, lookupErr := quoteRepo.FindMessageByPlatformID(ctx, accountID, chatID, normalizedID)
	if lookupErr != nil && !errors.Is(lookupErr, db.ErrNotFound) {
		return db.BuildChatMessageQuote(normalizedID, nil)
	}
	if lookupErr != nil {
		return db.BuildChatMessageQuote(normalizedID, nil)
	}
	return db.BuildChatMessageQuote(normalizedID, target)
}

// bindOutgoingPlatformMessageID 为本地出站消息记录平台返回的 PNM 标识；仓储不支持时静默跳过。
func (s *Service) bindOutgoingPlatformMessageID(ctx context.Context, accountID, messageKey, platformMessageID string) error {
	if s == nil || s.repository == nil || strings.TrimSpace(platformMessageID) == "" {
		return nil
	}
	// quoteRepo、supported 判断当前仓储是否支持绑定平台消息 ID。
	quoteRepo, supported := s.repository.(messageQuoteRepository)
	if !supported {
		return nil
	}
	return quoteRepo.BindPlatformMessageID(ctx, accountID, messageKey, platformMessageID)
}

// backfillStoredQuote 在历史同步发现比已落库记录更完整的引用信息时回写数据库并更新返回对象。
func (s *Service) backfillStoredQuote(ctx context.Context, accountID string, stored *db.ChatMessage, incoming *db.ChatMessageQuote) error {
	if s == nil || s.repository == nil || stored == nil || !needsQuoteBackfill(stored.ReplyTo, incoming) {
		return nil
	}
	// quoteRepo、supported 判断当前仓储是否支持更新引用回复快照。
	quoteRepo, supported := s.repository.(messageQuoteRepository)
	if !supported {
		return nil
	}
	// updateErr 保存回写历史消息引用快照时的持久化错误。
	if updateErr := quoteRepo.UpdateMessageQuote(ctx, accountID, stored.MessageKey, incoming); updateErr != nil {
		return updateErr
	}
	stored.ReplyTo = cloneChatMessageQuote(incoming)
	return nil
}

// needsQuoteBackfill 判断新解析出的引用快照是否比已落库记录更新或更完整。
func needsQuoteBackfill(existing, incoming *db.ChatMessageQuote) bool {
	if incoming == nil || strings.TrimSpace(incoming.MessageID) == "" {
		return false
	}
	if existing == nil || existing.MessageID != incoming.MessageID {
		return true
	}
	if existing.MessageType == "" && incoming.MessageType != "" {
		return true
	}
	if existing.Direction == "" && incoming.Direction != "" {
		return true
	}
	if existing.Content == "" && incoming.Content != "" {
		return true
	}
	if existing.ItemID == "" && incoming.ItemID != "" {
		return true
	}
	return false
}

// cloneChatMessageQuote 返回引用快照的浅拷贝，避免多条消息共享同一指针。
func cloneChatMessageQuote(quote *db.ChatMessageQuote) *db.ChatMessageQuote {
	if quote == nil {
		return nil
	}
	// copied 保存独立副本。
	copied := *quote
	return &copied
}
