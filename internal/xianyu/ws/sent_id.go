package ws

import (
	"context"
	"fmt"
	"strings"
)

// sentMessageIDCaptureKey 是传递发送成功后平台 PNM 消息 ID 捕获指针的上下文键。
type sentMessageIDCaptureKey struct{}

// WithSentMessageIDCapture 在发送上下文中挂载一个可选字符串指针，用于在 sendByReceiverScope 返回 200 时记录平台分配的 messageId。
// target 为 nil 时直接返回原上下文，不改变任何发送行为或自动化回显确认语义。
func WithSentMessageIDCapture(ctx context.Context, target *string) context.Context {
	if target == nil {
		return ctx
	}
	return context.WithValue(ctx, sentMessageIDCaptureKey{}, target)
}

// captureSentPlatformMessageID 从 sendByReceiverScope 的 200 响应 body.messageId 中提取平台 PNM 标识并写入调用方指针。
func captureSentPlatformMessageID(ctx context.Context, response map[string]any) {
	if ctx == nil || response == nil {
		return
	}
	// target 和 ok 保存调用方挂载的接收指针及其存在性。
	target, ok := ctx.Value(sentMessageIDCaptureKey{}).(*string)
	if !ok || target == nil {
		return
	}
	// body 和 bodyOK 保存平台成功响应中的业务主体。
	body, bodyOK := response["body"].(map[string]any)
	if !bodyOK {
		return
	}
	// messageID 保存平台返回的规范消息 ID，空串和占位文本不写回。
	messageID := strings.TrimSpace(fmt.Sprint(body["messageId"]))
	if messageID == "" || messageID == "<nil>" {
		return
	}
	*target = messageID
}
