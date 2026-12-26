package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	orderapp "xianyu-go/internal/application/orders"
	"xianyu-go/internal/auth"
)

// agreeRefundResponse 是同意退款成功响应。
type agreeRefundResponse struct {
	OrderID  string `json:"order_id"`
	RefundID string `json:"refund_id,omitempty"`
	Status   string `json:"status"`
	Message  string `json:"message"`
}

// agreeRefund 由卖家同意一笔未发货订单的买家退款申请（货源台 goofish 专用，逐单，只请求平台同意一次）。
// 200 平台确认已同意退款；403 无权；404 订单不存在；409 refund_not_agreeable 当前不可同意（未申请/已发货/状态不符）；
// 502 refund_agree_failed 平台明确未同意，refund_agree_uncertain 结果未知（不得自动重试）；503 能力未装配。
func (s *Server) agreeRefund(w http.ResponseWriter, r *http.Request) {
	// orderID 是路径参数传入并去除空白的订单编号。
	orderID := strings.TrimSpace(chi.URLParam(r, "order_id"))
	if orderID == "" {
		writeErr(w, http.StatusBadRequest, "缺少订单ID")
		return
	}
	// sess 是当前已认证管理员的登录会话信息。
	sess := auth.SessionFromContext(r.Context())
	// result 保存应用层同意退款的业务结果，err 保存能力未装配或系统级异常。
	result, err := s.orders().AgreeRefund(r.Context(), orderapp.AgreeRefundRequest{UserID: sess.UserID, OrderID: orderID})
	if errors.Is(err, orderapp.ErrRefundAgreeUnavailable) {
		writeInternalErr(w, r, http.StatusServiceUnavailable, err.Error(), err)
		return
	}
	if err != nil {
		writeInternalErr(w, r, http.StatusInternalServerError, "同意退款失败", err)
		return
	}
	switch result.Status {
	case "succeeded":
		writeJSON(w, http.StatusOK, agreeRefundResponse{OrderID: orderID, RefundID: result.RefundID, Status: result.Status, Message: result.Message})
	case "not_found":
		writeErr(w, http.StatusNotFound, result.Message)
	case "forbidden":
		writeErr(w, http.StatusForbidden, result.Message)
	case "not_agreeable":
		writeErrDetails(w, http.StatusConflict, "refund_not_agreeable", result.Message, "", nil)
	case "uncertain":
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "refund_agree_uncertain", result.Message, "", nil)
	default:
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "refund_agree_failed", result.Message, "", nil)
	}
}
