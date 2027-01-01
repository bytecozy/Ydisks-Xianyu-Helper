package ws

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// TestSendChatContentCapturesPlatformMessageID 验证 sendByReceiverScope 返回 200 时能稳定捕获文本、图片与商品卡片的平台 PNM ID。
func TestSendChatContentCapturesPlatformMessageID(t *testing.T) {
	// server 模拟闲鱼 WebSocket 服务，按发送顺序回包带真实 body.messageId 的 200 响应。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// conn、acceptErr 保存服务端升级后的 WebSocket 连接与错误。
		conn, acceptErr := websocket.Accept(w, r, nil)
		if acceptErr != nil {
			return
		}
		defer conn.CloseNow()
		// expectedIDs 保存三次发送依次返回的平台 PNM 消息 ID。
		expectedIDs := []string{"4479425483890.PNM", "4479425483891.PNM", "4479425483892.PNM"}
		// index 表示当前处理的第几次发送请求。
		for index, platformID := range expectedIDs {
			// _, raw, readErr 保存客户端发出的原始请求帧。
			_, raw, readErr := conn.Read(r.Context())
			if readErr != nil {
				return
			}
			// req 保存解码后的 LWP 请求信封，以便按原 mid 回包。
			var req map[string]any
			// unmarshalErr 保存解码测试请求帧时的 JSON 解析错误。
			if unmarshalErr := json.Unmarshal(raw, &req); unmarshalErr != nil {
				return
			}
			// headers 保存请求头，用于原样回传 mid。
			headers, _ := req["headers"].(map[string]any)
			// resp 还原真实 sendByReceiverScope 的 200 响应结构。
			resp := map[string]any{
				"code":    200,
				"headers": map[string]any{"mid": headers["mid"]},
				"body": map[string]any{
					"messageId": platformID,
					"createAt":  int64(1798807610681 + index),
				},
			}
			// encoded、marshalErr 保存编码后的响应帧。
			encoded, marshalErr := json.Marshal(resp)
			if marshalErr != nil {
				return
			}
			_ = conn.Write(r.Context(), websocket.MessageText, encoded)
		}
	}))
	defer server.Close()

	// ctx 提供整个测试过程的超时取消边界。
	ctx := context.Background()
	// wsURL 将测试 HTTP 地址转换为 WebSocket 地址。
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	// rawConn、_, dialErr 保存客户端原始 WebSocket 连接。
	rawConn, _, dialErr := websocket.Dial(ctx, wsURL, nil)
	if dialErr != nil {
		t.Fatalf("dial test ws: %v", dialErr)
	}
	// client 构造测试使用的 ws.Conn 实例。
	client := &Conn{
		ws:       rawConn,
		pending:  make(map[string]chan map[string]any),
		sendGate: make(chan struct{}, 1),
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	client.readCtx, client.readCancel = context.WithCancel(ctx)
	defer client.Close()
	client.ensureReadPump()

	// textID 保存文本发送捕获到的平台 PNM ID。
	var textID string
	// textSendErr 保存文本发送调用的错误结果。
	if textSendErr := client.SendText(WithSentMessageIDCapture(ctx, &textID), "2201532626836", "70304902538", "3478498620", "HSR1979 还在"); textSendErr != nil {
		t.Fatalf("SendText: %v", textSendErr)
	}
	if textID != "4479425483890.PNM" {
		t.Fatalf("text platform message id=%q, want 4479425483890.PNM", textID)
	}

	// imageID 保存图片发送捕获到的平台 PNM ID。
	var imageID string
	// imageSendErr 保存图片发送调用的错误结果。
	if imageSendErr := client.SendImage(WithSentMessageIDCapture(ctx, &imageID), "2201532626836", "70304902538", "3478498620", "https://img.example/a.png", 800, 600); imageSendErr != nil {
		t.Fatalf("SendImage: %v", imageSendErr)
	}
	if imageID != "4479425483891.PNM" {
		t.Fatalf("image platform message id=%q, want 4479425483891.PNM", imageID)
	}

	// itemID 保存商品卡片发送捕获到的平台 PNM ID。
	var itemID string
	// itemSendErr 保存商品卡片发送调用的错误结果。
	if itemSendErr := client.SendItemCard(WithSentMessageIDCapture(ctx, &itemID), "2201532626836", "70304902538", "3478498620", "1109568455133", "测试商品", "https://img.example/item.jpg", "179"); itemSendErr != nil {
		t.Fatalf("SendItemCard: %v", itemSendErr)
	}
	if itemID != "4479425483892.PNM" {
		t.Fatalf("item platform message id=%q, want 4479425483892.PNM", itemID)
	}
}
