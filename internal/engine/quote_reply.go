package engine

import (
	"encoding/json"
	"strings"
)

// extractReplyMessageIDFromExtension 从实时消息 1.10 扩展节点读取引用回复目标的平台消息 ID。
// 闲鱼 iOS 客户端同时写入 1.10.replyMessageId 与 1.10.extJson.replyMessageId，Web 客户端仅写入 1.10.extJson.replyMessageId。
func extractReplyMessageIDFromExtension(m10 map[string]any) string {
	if m10 == nil {
		return ""
	}
	// directID 保存 1.10 顶层直接声明的被引用消息 ID（iOS 常见）。
	if directID := strings.TrimSpace(toString(m10["replyMessageId"])); directID != "" && directID != "<nil>" {
		return directID
	}
	// extRaw 保存 1.10.extJson 字段的原始 JSON 字符串或对象。
	extRaw := m10["extJson"]
	// extMap 保存解析后的 extJson 对象。
	var extMap map[string]any
	switch // typed 表示 extJson 字段的实际协议载体类型。
	typed := extRaw.(type) {
	case map[string]any:
		extMap = typed
	case string:
		_ = json.Unmarshal([]byte(typed), &extMap)
	}
	if extMap == nil {
		return ""
	}
	// nestedID 保存 extJson 内部声明的被引用消息 ID（Web 与 iOS 均写入）。
	if nestedID := strings.TrimSpace(toString(extMap["replyMessageId"])); nestedID != "" && nestedID != "<nil>" {
		return nestedID
	}
	return ""
}
