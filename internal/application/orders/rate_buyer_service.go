package orders

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrOrderRateUnavailable 表示订单运行时没有装配卖家评价买家能力。
var ErrOrderRateUnavailable = errors.New("评价买家能力未初始化")

// DefaultRateBuyerFeedback 是未传评价文案时使用的默认好评文案。
const DefaultRateBuyerFeedback = "不错的买家，交易愉快"

// MaxRateBuyerFeedbackRunes 是闲鱼评价文案的最大字符数限制。
const MaxRateBuyerFeedbackRunes = 500

// RateBuyerRequest 描述卖家给已完成订单买家好评的请求（货源台 goofish 专用，逐单）。
type RateBuyerRequest struct {
	UserID   int64
	OrderID  string
	Feedback string
}

// OrderRateCallResult 描述平台评价买家调用结果和账号凭证变化。
type OrderRateCallResult struct {
	Success              bool
	AlreadyRated         bool
	NotRateable          bool
	Uncertain            bool
	Messages             []string
	RuntimeCookie        string
	RuntimeCookieChanged bool
	Err                  error
}

// RateBuyerResult 描述卖家评价买家用例的结果。
type RateBuyerResult struct {
	OrderID string
	// Status 是结果状态：succeeded、already_rated、failed、uncertain、not_rateable、not_found、forbidden、invalid。
	Status  string
	Message string
}

// OrderBuyerRater 是订单运行时可选实现的卖家评价买家能力。
type OrderBuyerRater interface {
	RateBuyerBySeller(ctx context.Context, cookieID, orderID, feedback string, userID int64) OrderRateCallResult
}

// RateBuyer 给当前用户账号下一笔已完成（completed）订单的买家发送好评。
// 只请求平台一次，平台提示已评价时按 already_rated 成功收口，结果不确定时不重试。
func (s *ManualShipService) RateBuyer(ctx context.Context, request RateBuyerRequest) (RateBuyerResult, error) {
	if s == nil || s.repository == nil || s.runtime == nil {
		return RateBuyerResult{}, errors.New("评价买家依赖未初始化")
	}
	// rater 是运行时实现的卖家评价买家端口，ok 标记该扩展能力是否已装配。
	rater, ok := s.runtime.(OrderBuyerRater)
	if !ok || !s.runtime.MTopAvailable() {
		return RateBuyerResult{}, ErrOrderRateUnavailable
	}
	// orderID 保存去除空白后的待评价订单编号。
	orderID := strings.TrimSpace(request.OrderID)
	// feedback 保存规整后的好评文案，空值将回落到默认文案。
	feedback := strings.TrimSpace(request.Feedback)
	if utf8.RuneCountInString(feedback) > MaxRateBuyerFeedbackRunes {
		return RateBuyerResult{OrderID: orderID, Status: "invalid", Message: "评价文案过长"}, nil
	}
	if feedback == "" {
		feedback = DefaultRateBuyerFeedback
	}
	// result 保存本次评价买家用例的最终结果。
	result := RateBuyerResult{OrderID: orderID}
	// ownedCookieIDs 保存当前用户拥有的账号 ID 列表，err 是查询归属失败原因。
	ownedCookieIDs, err := s.repository.ListOwnedIDs(ctx, request.UserID)
	if err != nil {
		return RateBuyerResult{}, err
	}
	// order 是待评价的本地订单记录，getErr 是读取订单失败原因。
	order, getErr := s.repository.GetOrder(ctx, orderID)
	if getErr != nil || order == nil {
		result.Status, result.Message = "not_found", "订单不存在"
		return result, nil
	}
	if !containsOwnedCookieID(ownedCookieIDs, order.CookieID) {
		result.Status, result.Message = "forbidden", "无权操作此订单"
		return result, nil
	}
	// status 是归一化后的本地订单状态，仅已完成订单允许评价买家。
	if status := NormalizeOrderStatus(strings.TrimSpace(order.OrderStatus)); status != "completed" {
		result.Status, result.Message = "not_rateable", "仅已完成（completed）订单可以评价买家（当前 "+status+"）"
		return result, nil
	}
	// call 保存平台评价买家接口的执行结果与 Cookie 更新信息。
	call := rater.RateBuyerBySeller(ctx, order.CookieID, orderID, feedback, request.UserID)
	if call.RuntimeCookieChanged {
		s.runtime.UpdateRunningCookie(ctx, order.CookieID, call.RuntimeCookie)
	}
	switch {
	case call.AlreadyRated:
		result.Status, result.Message = "already_rated", "闲鱼提示该订单已评价过"
	case call.Success:
		result.Status, result.Message = "succeeded", "闲鱼已给买家好评"
	case call.NotRateable:
		result.Status = "not_rateable"
		if call.Err != nil {
			result.Message = call.Err.Error()
		} else if len(call.Messages) > 0 {
			result.Message = strings.Join(call.Messages, "; ")
		} else {
			result.Message = "当前订单不可评价"
		}
	case call.Uncertain:
		result.Status, result.Message = "uncertain", "评价结果未知，请到闲鱼核对，不要重复评价"
		if call.Err != nil {
			result.Message += ": " + call.Err.Error()
		}
	default:
		result.Status, result.Message = "failed", "闲鱼未完成评价"
		if call.Err != nil {
			result.Message += ": " + call.Err.Error()
		} else if len(call.Messages) > 0 {
			result.Message += ": " + strings.Join(call.Messages, "; ")
		}
	}
	return result, nil
}
