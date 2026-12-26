package orders

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// rateBuyerRuntimeFake 在手动发货运行时替身上补充卖家评价买家桩实现。
type rateBuyerRuntimeFake struct {
	manualShipRuntimeFake
	// result 保存预设的平台评价接口返回结果。
	result OrderRateCallResult
	// calls 记录触发平台评价的订单编号序列。
	calls []string
	// feedbacks 记录每次调用传入平台的评价文案。
	feedbacks []string
}

// RateBuyerBySeller 记录被调用的订单与文案并返回预设评价结果。
func (f *rateBuyerRuntimeFake) RateBuyerBySeller(_ context.Context, _, orderID, feedback string, _ int64) OrderRateCallResult {
	f.calls = append(f.calls, orderID)
	f.feedbacks = append(f.feedbacks, feedback)
	return f.result
}

// TestRateBuyerGuardsAndOutcomes 验证卖家评价买家的权限、订单状态守卫、文案校验及各类平台返回映射。
func TestRateBuyerGuardsAndOutcomes(t *testing.T) {
	// repository 构造覆盖待发货、已发货、已完成及非本人订单的仓储替身。
	repository := &manualShipRepositoryFake{ownedIDs: []string{"cookie-1"}, orders: map[string]*Order{
		"paid":      {OrderID: "paid", CookieID: "cookie-1", OrderStatus: "2"},
		"shipped":   {OrderID: "shipped", CookieID: "cookie-1", OrderStatus: "3"},
		"completed": {OrderID: "completed", CookieID: "cookie-1", OrderStatus: "4"},
		"other":     {OrderID: "other", CookieID: "cookie-9", OrderStatus: "4"},
	}}
	// runtime 模拟支持评价买家的 MTOP 运行时。
	runtime := &rateBuyerRuntimeFake{
		manualShipRuntimeFake: manualShipRuntimeFake{mtopAvailable: true},
		result:                OrderRateCallResult{Success: true},
	}
	// service 是待测的订单人工操作应用服务。
	service := NewManualShipService(repository, runtime)

	// cases 定义各订单场景对应的预期用例返回状态。
	cases := map[string]string{
		"paid":      "not_rateable",
		"shipped":   "not_rateable",
		"completed": "succeeded",
		"other":     "forbidden",
		"missing":   "not_found",
	}
	// orderID 是当前测试订单号，expected 是期望的业务状态码。
	for orderID, expected := range cases {
		// res 保存评价用例输出，err 保存系统级异常。
		res, err := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: orderID})
		if err != nil || res.Status != expected {
			t.Fatalf("%s expected %s, got res=%+v err=%v", orderID, expected, res, err)
		}
	}
	if len(runtime.calls) != 1 || runtime.feedbacks[0] != DefaultRateBuyerFeedback {
		t.Fatalf("expected 1 call with default feedback, got calls=%v feedbacks=%v", runtime.calls, runtime.feedbacks)
	}

	// res 和 err 验证传入自定义评价文案时原样透传给平台。
	res, err := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed", Feedback: "沟通爽快，秒确认！"})
	if err != nil || res.Status != "succeeded" || runtime.feedbacks[1] != "沟通爽快，秒确认！" {
		t.Fatalf("custom feedback failed: res=%+v err=%v feedbacks=%v", res, err, runtime.feedbacks)
	}

	// res 验证超长评价文案在调用平台前被拦截并返回 invalid。
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed", Feedback: strings.Repeat("好", 501)}); res.Status != "invalid" {
		t.Fatalf("expected invalid for long feedback, got %+v", res)
	}

	runtime.result = OrderRateCallResult{Success: true, AlreadyRated: true}
	// res 验证平台返回已评价时收口为 already_rated。
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "already_rated" {
		t.Fatalf("expected already_rated, got %+v", res)
	}

	runtime.result = OrderRateCallResult{NotRateable: true, Err: errors.New("超出30天的订单不允许评价")}
	// res 验证超期等不可评价场景映射为 not_rateable。
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "not_rateable" {
		t.Fatalf("expected not_rateable, got %+v", res)
	}

	runtime.result = OrderRateCallResult{Uncertain: true}
	// res 验证平台结果未知时返回 uncertain，避免重复评价。
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "uncertain" {
		t.Fatalf("expected uncertain, got %+v", res)
	}
}
