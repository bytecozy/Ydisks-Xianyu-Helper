package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	orderapp "xianyu-go/internal/application/orders"
)

// orderClosePortFake 在订单端口替身上加上卖家关闭订单。
type orderClosePortFake struct {
	orderAdapterPortFake
	// result 是关闭订单用例结果。
	result orderapp.CloseOrderResult
}

// CloseOrder 返回测试配置的关闭结果。
func (f orderClosePortFake) CloseOrder(context.Context, orderapp.CloseOrderRequest) (orderapp.CloseOrderResult, error) {
	return f.result, nil
}

// TestCloseOrderRoute 验证关闭订单接口的成功契约和错误约定。
func TestCloseOrderRoute(t *testing.T) {
	// server、cleanup 构造带真实路由器的隔离测试服务。
	server, _, cleanup := newTestServer(t)
	defer cleanup()
	// handler 是测试服务的完整 HTTP 路由器。
	handler := server.Router()
	// session 是登录后的管理员会话 Cookie。
	session := loginHelper(t, handler)
	server.applications.orders = orderClosePortFake{result: orderapp.CloseOrderResult{OrderID: "o1", Status: "succeeded", Message: "闲鱼已关闭订单"}}
	serveOpenAPISuccess(t, handler, session, http.MethodPost, "/api/v1/orders/o1/close", "")

	// cases 覆盖不可关闭、关闭失败、不确定与订单不存在的响应契约。
	cases := []struct {
		status     string
		wantStatus int
		wantCode   string
	}{
		{"not_closable", 409, "order_not_closable"},
		{"failed", 502, "order_close_failed"},
		{"uncertain", 502, "order_close_uncertain"},
		{"not_found", 404, ""},
	}
	// tc 是当前验证的关闭订单错误场景。
	for _, tc := range cases {
		server.applications.orders = orderClosePortFake{result: orderapp.CloseOrderResult{OrderID: "o1", Status: tc.status, Message: "原因"}}
		// request 是当前场景的关闭订单 HTTP 请求。
		request := httptest.NewRequest(http.MethodPost, "/api/v1/orders/o1/close", nil)
		request.AddCookie(session)
		// recorder 保存当前场景的实际响应。
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		// payload 解码统一错误信封中的业务错误码。
		var payload struct{ Code string }
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
		if recorder.Code != tc.wantStatus || (tc.wantCode != "" && payload.Code != tc.wantCode) {
			t.Fatalf("%s: status=%d body=%s", tc.status, recorder.Code, recorder.Body.String())
		}
		assertOpenAPIResponse(t, request, recorder)
	}
	server.applications.orders = orderAdapterPortFake{}
	// request 是未装配关闭订单端口时的探测请求。
	request := httptest.NewRequest(http.MethodPost, "/api/v1/orders/o1/close", nil)
	request.AddCookie(session)
	// recorder 记录未装配端口时的 503 响应。
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("未装配应为 503: %d", recorder.Code)
	}
}

// orderAgreeRefundPortFake 在订单端口替身上加上卖家同意退款。
type orderAgreeRefundPortFake struct {
	orderAdapterPortFake
	// result 是同意退款用例结果。
	result orderapp.AgreeRefundResult
}

// AgreeRefund 返回测试配置的同意退款结果。
func (f orderAgreeRefundPortFake) AgreeRefund(context.Context, orderapp.AgreeRefundRequest) (orderapp.AgreeRefundResult, error) {
	return f.result, nil
}

// TestAgreeRefundRoute 验证同意退款接口的成功契约和错误约定。
func TestAgreeRefundRoute(t *testing.T) {
	// server、cleanup 构造带真实路由器的隔离测试服务。
	server, _, cleanup := newTestServer(t)
	defer cleanup()
	// handler 是测试服务的完整 HTTP 路由器。
	handler := server.Router()
	// session 是登录后的管理员会话 Cookie。
	session := loginHelper(t, handler)
	server.applications.orders = orderAgreeRefundPortFake{result: orderapp.AgreeRefundResult{OrderID: "o1", RefundID: "ref-o1", Status: "succeeded", Message: "闲鱼已同意退款"}}
	serveOpenAPISuccess(t, handler, session, http.MethodPost, "/api/v1/orders/o1/agree-refund", "")

	// cases 覆盖不可同意、失败、不确定与未找到的响应契约。
	cases := []struct {
		// status 是用例返回状态。
		status string
		// wantStatus 是期望 HTTP 状态码。
		wantStatus int
		// wantCode 是期望业务错误码。
		wantCode string
	}{
		{"not_agreeable", http.StatusConflict, "refund_not_agreeable"},
		{"failed", http.StatusBadGateway, "refund_agree_failed"},
		{"uncertain", http.StatusBadGateway, "refund_agree_uncertain"},
		{"not_found", http.StatusNotFound, ""},
	}
	// tc 是当前验证的错误响应场景。
	for _, tc := range cases {
		server.applications.orders = orderAgreeRefundPortFake{result: orderapp.AgreeRefundResult{OrderID: "o1", Status: tc.status, Message: "原因"}}
		// request 是当前场景的同意退款 HTTP 请求。
		request := httptest.NewRequest(http.MethodPost, "/api/v1/orders/o1/agree-refund", nil)
		request.AddCookie(session)
		// recorder 保存当前场景的实际响应。
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		// payload 解码统一错误信封中的错误码。
		var payload struct{ Code string }
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
		if recorder.Code != tc.wantStatus || (tc.wantCode != "" && payload.Code != tc.wantCode) {
			t.Fatalf("%s: status=%d body=%s", tc.status, recorder.Code, recorder.Body.String())
		}
		assertOpenAPIResponse(t, request, recorder)
	}
}

// orderRateBuyerPortFake 在订单端口替身上加上卖家评价买家。
type orderRateBuyerPortFake struct {
	orderAdapterPortFake
	// result 是评价买家用例结果。
	result orderapp.RateBuyerResult
}

// RateBuyer 返回测试配置的评价买家结果。
func (f orderRateBuyerPortFake) RateBuyer(context.Context, orderapp.RateBuyerRequest) (orderapp.RateBuyerResult, error) {
	return f.result, nil
}

// TestRateBuyerRoute 验证卖家评价买家接口的成功契约和错误约定。
func TestRateBuyerRoute(t *testing.T) {
	// server、cleanup 构造带真实路由器的隔离测试服务。
	server, _, cleanup := newTestServer(t)
	defer cleanup()
	// handler 是测试服务的完整 HTTP 路由器。
	handler := server.Router()
	// session 是登录后的管理员会话 Cookie。
	session := loginHelper(t, handler)
	server.applications.orders = orderRateBuyerPortFake{result: orderapp.RateBuyerResult{OrderID: "o1", Status: "succeeded", Message: "闲鱼已评价买家"}}
	serveOpenAPISuccess(t, handler, session, http.MethodPost, "/api/v1/orders/o1/rate-buyer", `{"feedback":"好评"}`)

	// cases 覆盖不可评价、失败、不确定与未找到的响应契约。
	cases := []struct {
		// status 是用例返回状态。
		status string
		// wantStatus 是期望 HTTP 状态码。
		wantStatus int
		// wantCode 是期望业务错误码。
		wantCode string
	}{
		{"not_rateable", http.StatusConflict, "order_not_rateable"},
		{"failed", http.StatusBadGateway, "order_rate_failed"},
		{"uncertain", http.StatusBadGateway, "order_rate_uncertain"},
		{"not_found", http.StatusNotFound, ""},
	}
	// tc 是当前验证的错误响应场景。
	for _, tc := range cases {
		server.applications.orders = orderRateBuyerPortFake{result: orderapp.RateBuyerResult{OrderID: "o1", Status: tc.status, Message: "原因"}}
		// request 是当前场景的评价买家 HTTP 请求。
		request := httptest.NewRequest(http.MethodPost, "/api/v1/orders/o1/rate-buyer", nil)
		request.AddCookie(session)
		// recorder 保存当前场景的实际响应。
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		// payload 解码统一错误信封中的错误码。
		var payload struct{ Code string }
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
		if recorder.Code != tc.wantStatus || (tc.wantCode != "" && payload.Code != tc.wantCode) {
			t.Fatalf("%s: status=%d body=%s", tc.status, recorder.Code, recorder.Body.String())
		}
		assertOpenAPIResponse(t, request, recorder)
	}
}
