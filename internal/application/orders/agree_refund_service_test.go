package orders

import (
	"context"
	"errors"
	"testing"
)

// agreeRefundRuntimeFake 在手动发货运行时替身上补充卖家同意退款桩实现。
type agreeRefundRuntimeFake struct {
	manualShipRuntimeFake
	// result 保存预设的平台同意退款返回结果。
	result RefundAgreeCallResult
	// calls 记录实际触发平台调用的订单编号。
	calls []string
}

// AgreeRefundBySeller 记录被调用的订单号并返回预设的退款审批结果。
func (f *agreeRefundRuntimeFake) AgreeRefundBySeller(_ context.Context, _, orderID string, _ int64) RefundAgreeCallResult {
	f.calls = append(f.calls, orderID)
	return f.result
}

// TestAgreeRefundGuardsAndOutcomes 验证同意退款的归属权限、状态守卫以及各类平台返回映射。
func TestAgreeRefundGuardsAndOutcomes(t *testing.T) {
	// repository 构造覆盖未付款、待发货、退款中、已发货与他人的订单仓储替身。
	repository := &manualShipRepositoryFake{ownedIDs: []string{"cookie-1"}, orders: map[string]*Order{
		"unpaid":    {OrderID: "unpaid", CookieID: "cookie-1", OrderStatus: "1"},
		"paid":      {OrderID: "paid", CookieID: "cookie-1", OrderStatus: "2"},
		"refunding": {OrderID: "refunding", CookieID: "cookie-1", OrderStatus: "5"},
		"shipped":   {OrderID: "shipped", CookieID: "cookie-1", OrderStatus: "3"},
		"other":     {OrderID: "other", CookieID: "cookie-9", OrderStatus: "2"},
	}}
	// runtime 模拟可用的 MTOP 同意退款运行时。
	runtime := &agreeRefundRuntimeFake{
		manualShipRuntimeFake: manualShipRuntimeFake{mtopAvailable: true},
		result:                RefundAgreeCallResult{Success: true, RefundID: "ref-100"},
	}
	// service 是待测的订单人工操作应用服务。
	service := NewManualShipService(repository, runtime)
	// cases 定义各订单场景对应的预期用例返回状态。
	cases := map[string]string{
		"unpaid":    "not_agreeable",
		"paid":      "succeeded",
		"refunding": "succeeded",
		"shipped":   "not_agreeable",
		"other":     "forbidden",
		"missing":   "not_found",
	}
	// orderID 是当前测试订单号，expected 是期望的业务状态码。
	for orderID, expected := range cases {
		// res 保存用例执行结果，err 保存非业务级系统错误。
		res, err := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: orderID})
		if err != nil || res.Status != expected {
			t.Fatalf("%s expected %s, got res=%+v err=%v", orderID, expected, res, err)
		}
	}
	if len(runtime.calls) != 2 || repository.upsertOptions.OrderStatus != "cancelled" {
		t.Fatalf("only pending_ship/refunding call platform and upsert cancelled: calls=%v upsert=%+v", runtime.calls, repository.upsertOptions)
	}
	runtime.result = RefundAgreeCallResult{NotAgreeable: true, Err: errors.New("未找到退款单")}
	// res 验证平台明确不可同意时映射为 not_agreeable。
	if res, _ := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: "paid"}); res.Status != "not_agreeable" {
		t.Fatalf("expected not_agreeable, got %+v", res)
	}
	runtime.result = RefundAgreeCallResult{Uncertain: true}
	// res 验证平台结果未知时映射为 uncertain，禁止自动重试。
	if res, _ := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: "paid"}); res.Status != "uncertain" {
		t.Fatalf("expected uncertain, got %+v", res)
	}
}
