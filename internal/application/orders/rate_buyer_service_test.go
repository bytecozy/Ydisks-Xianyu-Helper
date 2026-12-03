package orders

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type rateBuyerRuntimeFake struct {
	manualShipRuntimeFake
	result    OrderRateCallResult
	calls     []string
	feedbacks []string
}

func (f *rateBuyerRuntimeFake) RateBuyerBySeller(_ context.Context, _, orderID, feedback string, _ int64) OrderRateCallResult {
	f.calls = append(f.calls, orderID)
	f.feedbacks = append(f.feedbacks, feedback)
	return f.result
}

func TestRateBuyerGuardsAndOutcomes(t *testing.T) {
	repository := &manualShipRepositoryFake{ownedIDs: []string{"cookie-1"}, orders: map[string]*Order{
		"paid":      {OrderID: "paid", CookieID: "cookie-1", OrderStatus: "2"},
		"shipped":   {OrderID: "shipped", CookieID: "cookie-1", OrderStatus: "3"},
		"completed": {OrderID: "completed", CookieID: "cookie-1", OrderStatus: "4"},
		"other":     {OrderID: "other", CookieID: "cookie-9", OrderStatus: "4"},
	}}
	runtime := &rateBuyerRuntimeFake{
		manualShipRuntimeFake: manualShipRuntimeFake{mtopAvailable: true},
		result:                OrderRateCallResult{Success: true},
	}
	service := NewManualShipService(repository, runtime)

	cases := map[string]string{
		"paid":      "not_rateable",
		"shipped":   "not_rateable",
		"completed": "succeeded",
		"other":     "forbidden",
		"missing":   "not_found",
	}
	for orderID, expected := range cases {
		res, err := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: orderID})
		if err != nil || res.Status != expected {
			t.Fatalf("%s expected %s, got res=%+v err=%v", orderID, expected, res, err)
		}
	}
	if len(runtime.calls) != 1 || runtime.feedbacks[0] != DefaultRateBuyerFeedback {
		t.Fatalf("expected 1 call with default feedback, got calls=%v feedbacks=%v", runtime.calls, runtime.feedbacks)
	}

	res, err := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed", Feedback: "沟通爽快，秒确认！"})
	if err != nil || res.Status != "succeeded" || runtime.feedbacks[1] != "沟通爽快，秒确认！" {
		t.Fatalf("custom feedback failed: res=%+v err=%v feedbacks=%v", res, err, runtime.feedbacks)
	}

	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed", Feedback: strings.Repeat("好", 501)}); res.Status != "invalid" {
		t.Fatalf("expected invalid for long feedback, got %+v", res)
	}

	runtime.result = OrderRateCallResult{Success: true, AlreadyRated: true}
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "already_rated" {
		t.Fatalf("expected already_rated, got %+v", res)
	}

	runtime.result = OrderRateCallResult{NotRateable: true, Err: errors.New("超出30天的订单不允许评价")}
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "not_rateable" {
		t.Fatalf("expected not_rateable, got %+v", res)
	}

	runtime.result = OrderRateCallResult{Uncertain: true}
	if res, _ := service.RateBuyer(context.Background(), RateBuyerRequest{UserID: 7, OrderID: "completed"}); res.Status != "uncertain" {
		t.Fatalf("expected uncertain, got %+v", res)
	}
}
