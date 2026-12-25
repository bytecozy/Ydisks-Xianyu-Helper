package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	orderapp "xianyu-go/internal/application/orders"
	"xianyu-go/internal/auth"
)

// rateBuyerRequest 是卖家评价买家接口的请求载荷。
type rateBuyerRequest struct {
	// Feedback 是可选的好评文案；留空时由应用层回落为默认文案。
	Feedback string `json:"feedback"`
}

// rateBuyerResponse 是卖家评价买家成功或已评价时的响应载荷。
type rateBuyerResponse struct {
	// OrderID 是被评价的订单编号。
	OrderID string `json:"order_id"`
	// Status 是本次操作收口状态（succeeded 或 already_rated）。
	Status string `json:"status"`
	// Message 是面向调用方的结果说明。
	Message string `json:"message"`
}

// rateBuyer 由卖家给一笔已完成（completed）订单的买家发送好评（货源台 goofish 专用，逐单，只请求平台一次）。
func (s *Server) rateBuyer(w http.ResponseWriter, r *http.Request) {
	// orderID 是路径参数传入并去除首尾空白的订单编号。
	orderID := strings.TrimSpace(chi.URLParam(r, "order_id"))
	if orderID == "" {
		writeErr(w, http.StatusBadRequest, "缺少订单ID")
		return
	}
	// payload 保存可选的评价文案请求体；允许空请求体使用默认文案。
	var payload rateBuyerRequest
	if r.Body != nil {
		// err 保存 JSON 解码失败原因（空体 EOF 视为使用默认文案）。
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "请求体 JSON 格式无效")
			return
		}
	}
	// sess 是当前已认证管理员的登录会话信息。
	sess := auth.SessionFromContext(r.Context())
	// result 保存应用层评价买家的业务结果，err 保存能力未装配或系统级异常。
	result, err := s.orders().RateBuyer(r.Context(), orderapp.RateBuyerRequest{
		UserID:   sess.UserID,
		OrderID:  orderID,
		Feedback: payload.Feedback,
	})
	if errors.Is(err, orderapp.ErrOrderRateUnavailable) {
		writeInternalErr(w, r, http.StatusServiceUnavailable, err.Error(), err)
		return
	}
	if err != nil {
		writeInternalErr(w, r, http.StatusInternalServerError, "评价买家失败", err)
		return
	}
	switch result.Status {
	case "succeeded", "already_rated":
		writeJSON(w, http.StatusOK, rateBuyerResponse{OrderID: orderID, Status: result.Status, Message: result.Message})
	case "invalid":
		writeErr(w, http.StatusBadRequest, result.Message)
	case "not_found":
		writeErr(w, http.StatusNotFound, result.Message)
	case "forbidden":
		writeErr(w, http.StatusForbidden, result.Message)
	case "not_rateable":
		writeErrDetails(w, http.StatusConflict, "order_not_rateable", result.Message, "", nil)
	case "uncertain":
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "order_rate_uncertain", result.Message, "", nil)
	default:
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "order_rate_failed", result.Message, "", nil)
	}
}
