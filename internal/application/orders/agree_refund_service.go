package orders

import (
	"context"
	"errors"
	"strings"
)

// ErrRefundAgreeUnavailable 表示订单运行时没有装配卖家同意退款能力。
var ErrRefundAgreeUnavailable = errors.New("同意退款能力未初始化")

// AgreeRefundRequest 描述卖家同意一笔退款申请的请求（货源台 goofish 专用，逐单）。
type AgreeRefundRequest struct {
	UserID  int64
	OrderID string
}

// RefundAgreeCallResult 描述平台同意退款调用结果和账号凭证变化。
type RefundAgreeCallResult struct {
	Success              bool
	Uncertain            bool
	NotAgreeable         bool
	RefundID             string
	Messages             []string
	RuntimeCookie        string
	RuntimeCookieChanged bool
	Err                  error
}

// AgreeRefundResult 描述卖家同意退款用例的结果。
type AgreeRefundResult struct {
	OrderID  string
	RefundID string
	// Status 是结果状态：succeeded、failed、uncertain、not_agreeable、not_found、forbidden。
	Status  string
	Message string
}

// OrderRefundApprover 是订单运行时可选实现的卖家同意退款能力。
type OrderRefundApprover interface {
	AgreeRefundBySeller(ctx context.Context, cookieID, orderID string, userID int64) RefundAgreeCallResult
}

// AgreeRefund 同意当前用户账号下一笔未发货已付款订单（pending_ship / refunding）的买家退款申请。
// 只请求平台同意一次，结果不确定时不重试。
func (s *ManualShipService) AgreeRefund(ctx context.Context, request AgreeRefundRequest) (AgreeRefundResult, error) {
	if s == nil || s.repository == nil || s.runtime == nil {
		return AgreeRefundResult{}, errors.New("同意退款依赖未初始化")
	}
	// approver 是运行时实现的卖家同意退款扩展端口，ok 标记该能力是否已装配。
	approver, ok := s.runtime.(OrderRefundApprover)
	if !ok || !s.runtime.MTopAvailable() {
		return AgreeRefundResult{}, ErrRefundAgreeUnavailable
	}
	// orderID 保存去除空白后的目标订单编号。
	orderID := strings.TrimSpace(request.OrderID)
	// result 保存本次同意退款用例的最终状态与说明。
	result := AgreeRefundResult{OrderID: orderID}
	// ownedCookieIDs 保存当前用户有权限操作的账号 ID 集合，err 是查询所有权失败原因。
	ownedCookieIDs, err := s.repository.ListOwnedIDs(ctx, request.UserID)
	if err != nil {
		return AgreeRefundResult{}, err
	}
	// order 是待同意退款的本地订单记录，getErr 是读取订单失败原因。
	order, getErr := s.repository.GetOrder(ctx, orderID)
	if getErr != nil || order == nil {
		result.Status, result.Message = "not_found", "订单不存在"
		return result, nil
	}
	if !containsOwnedCookieID(ownedCookieIDs, order.CookieID) {
		result.Status, result.Message = "forbidden", "无权操作此订单"
		return result, nil
	}
	// status 是归一化后的订单状态，仅未发货待发货或退款中允许自动同意退款。
	if status := NormalizeOrderStatus(strings.TrimSpace(order.OrderStatus)); status != "pending_ship" && status != "refunding" {
		result.Status, result.Message = "not_agreeable", "仅未发货的待发货或退款中订单可自动同意退款（当前 "+status+"）"
		return result, nil
	}
	// call 保存平台同意退款接口的执行结果与凭证变更。
	call := approver.AgreeRefundBySeller(ctx, order.CookieID, orderID, request.UserID)
	if call.RuntimeCookieChanged {
		s.runtime.UpdateRunningCookie(ctx, order.CookieID, call.RuntimeCookie)
	}
	result.RefundID = call.RefundID
	switch {
	case call.Success:
		// upsertErr 是同步本地订单为已取消状态时的落库错误，仅上报不撤销远端退款。
		if upsertErr := s.repository.UpsertOrder(ctx, orderID, UpsertOptions{CookieID: order.CookieID, OrderStatus: "cancelled"}); upsertErr != nil {
			s.runtime.ReportPersistenceFailure(orderID, upsertErr)
		}
		result.Status, result.Message = "succeeded", "闲鱼已同意退款"
	case call.NotAgreeable:
		result.Status = "not_agreeable"
		if call.Err != nil {
			result.Message = call.Err.Error()
		} else if len(call.Messages) > 0 {
			result.Message = strings.Join(call.Messages, "; ")
		} else {
			result.Message = "当前订单没有可同意的退款申请"
		}
	case call.Uncertain:
		result.Status, result.Message = "uncertain", "同意退款结果未知，请到闲鱼核对，不要重复操作"
		if call.Err != nil {
			result.Message += ": " + call.Err.Error()
		}
	default:
		result.Status, result.Message = "failed", "闲鱼未同意退款"
		if call.Err != nil {
			result.Message += ": " + call.Err.Error()
		} else if len(call.Messages) > 0 {
			result.Message += ": " + strings.Join(call.Messages, "; ")
		}
	}
	return result, nil
}
