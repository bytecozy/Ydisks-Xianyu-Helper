package orders

import (
	"context"
	"errors"
	"testing"
)

type agreeRefundRuntimeFake struct {
	manualShipRuntimeFake
	result RefundAgreeCallResult
	calls  []string
}

func (f *agreeRefundRuntimeFake) AgreeRefundBySeller(_ context.Context, _, orderID string, _ int64) RefundAgreeCallResult {
	f.calls = append(f.calls, orderID)
	return f.result
}

func TestAgreeRefundGuardsAndOutcomes(t *testing.T) {
	repository := &manualShipRepositoryFake{ownedIDs: []string{"cookie-1"}, orders: map[string]*Order{
		"unpaid":    {OrderID: "unpaid", CookieID: "cookie-1", OrderStatus: "1"},
		"paid":      {OrderID: "paid", CookieID: "cookie-1", OrderStatus: "2"},
		"refunding": {OrderID: "refunding", CookieID: "cookie-1", OrderStatus: "5"},
		"shipped":   {OrderID: "shipped", CookieID: "cookie-1", OrderStatus: "3"},
		"other":     {OrderID: "other", CookieID: "cookie-9", OrderStatus: "2"},
	}}
	runtime := &agreeRefundRuntimeFake{
		manualShipRuntimeFake: manualShipRuntimeFake{mtopAvailable: true},
		result:                RefundAgreeCallResult{Success: true, RefundID: "ref-100"},
	}
	service := NewManualShipService(repository, runtime)
	cases := map[string]string{
		"unpaid":    "not_agreeable",
		"paid":      "succeeded",
		"refunding": "succeeded",
		"shipped":   "not_agreeable",
		"other":     "forbidden",
		"missing":   "not_found",
	}
	for orderID, expected := range cases {
		res, err := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: orderID})
		if err != nil || res.Status != expected {
			t.Fatalf("%s expected %s, got res=%+v err=%v", orderID, expected, res, err)
		}
	}
	if len(runtime.calls) != 2 || repository.upsertOptions.OrderStatus != "cancelled" {
		t.Fatalf("only pending_ship/refunding call platform and upsert cancelled: calls=%v upsert=%+v", runtime.calls, repository.upsertOptions)
	}
	runtime.result = RefundAgreeCallResult{NotAgreeable: true, Err: errors.New("未找到退款单")}
	if res, _ := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: "paid"}); res.Status != "not_agreeable" {
		t.Fatalf("expected not_agreeable, got %+v", res)
	}
	runtime.result = RefundAgreeCallResult{Uncertain: true}
	if res, _ := service.AgreeRefund(context.Background(), AgreeRefundRequest{UserID: 7, OrderID: "paid"}); res.Status != "uncertain" {
		t.Fatalf("expected uncertain, got %+v", res)
	}
}
