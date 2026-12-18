package browser

import (
	"testing"
)

// TestOrderStatusMap 封装Test订单状态Map业务协调。
func TestOrderStatusMap(t *testing.T) {
	// cases 用于本次流程后续判断的cases
	cases := []struct {
		code   int
		expect string
	}{
		{1, "processing"}, {2, "pending_ship"}, {3, "shipped"},
		{4, "completed"}, {5, "refunding"}, {6, "cancelled"},
		{7, "refunding"}, {8, "refunding"}, {9, "refunding"},
		{10, "refunding"}, {11, "refunding"}, {12, "cancelled"},
	}
	// c 表示当前遍历过程中的c
	for _, c := range cases {
		if // s、ok 用于本次流程后续判断的s、ok
		s, ok := orderStatusMap[c.code]; !ok || s != c.expect {
			t.Errorf("orderStatusMap[%d] = %q, want %q", c.code, s, c.expect)
		}
	}
}

// TestParseAPIResponseStatusCode 封装TestParseAPI响应状态Code业务协调。
func TestParseAPIResponseStatusCode(t *testing.T) {
	// od 用于本次流程后续判断的od
	od := &OrderDetail{}
	// data 用于本次流程后续判断的数据
	data := map[string]any{
		"utArgs": map[string]any{"orderStatus": float64(2)},
	}
	parseAPIResponse(od, data)
	if od.OrderStatus != "pending_ship" {
		t.Errorf("got %q, want pending_ship", od.OrderStatus)
	}
}

// TestParseAPIResponseRefundSubstates 验证浏览器回退解析不会把退款中状态码 8/11 误判为已取消或已完成。
func TestParseAPIResponseRefundSubstates(t *testing.T) {
	// cases 覆盖已发货退款待处理（8）与拒退客服介入（11）两种真实载荷。
	cases := []struct {
		name string
		data map[string]any
		want string
	}{
		{
			name: "buyer refund requested code 8",
			data: map[string]any{
				"utArgs": map[string]any{
					"orderStatus":     "8",
					"orderMainTitle":  "买家申请退款，请尽快处理",
					"orderStatusName": "买家申请退款，需要卖家确认退款协议",
				},
			},
			want: "refunding",
		},
		{
			name: "seller rejected dispute code 11",
			data: map[string]any{
				"utArgs": map[string]any{
					"orderStatus":     float64(11),
					"orderMainTitle":  "客服介入中",
					"orderStatusName": "卖家不同意退款协议，等待买家修改",
				},
			},
			want: "refunding",
		},
		{
			name: "refund succeeded code 12",
			data: map[string]any{
				"utArgs": map[string]any{
					"orderStatus":     "12",
					"orderMainTitle":  "交易关闭，有退款",
					"orderStatusName": "退款成功",
				},
			},
			want: "cancelled",
		},
	}
	// tc 是当前验证的浏览器解析状态场景。
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// od 是待填充的浏览器订单详情结构。
			od := &OrderDetail{}
			parseAPIResponse(od, tc.data)
			if od.OrderStatus != tc.want {
				t.Fatalf("got %q, want %q", od.OrderStatus, tc.want)
			}
		})
	}
}

// TestParseAPIResponseAmountFromComponentData 封装TestParseAPI响应AmountFromComponent数据业务协调。
func TestParseAPIResponseAmountFromComponentData(t *testing.T) {
	// od 用于本次流程后续判断的od
	od := &OrderDetail{}
	// data 用于本次流程后续判断的数据
	data := map[string]any{
		"components": []any{
			map[string]any{
				"render": "orderInfoVO",
				"data": map[string]any{
					"priceInfo": map[string]any{
						"amount": map[string]any{"value": "0.88"},
					},
				},
			},
		},
	}
	parseAPIResponse(od, data)
	if od.Amount != "0.88" {
		t.Fatalf("Amount=%q want 0.88", od.Amount)
	}
}

// TestExtractPaidAmountFromText 封装TestExtractPaidAmountFrom文本业务协调。
func TestExtractPaidAmountFromText(t *testing.T) {
	// cases 用于本次流程后续判断的cases
	cases := map[string]string{
		"商品标价\n¥99.00\n实付款 ¥0.88\n交易成功": "0.88",
		"订单信息\n实付金额\n￥12.50\n订单编号":      "12.50",
		"合计\n6.00\n其他信息":                "6.00",
		"商品价格\n¥19.90\n没有付款标签":          "",
	}
	// input、want 表示当前遍历过程中的input、want
	for input, want := range cases {
		if // got 用于本次流程后续判断的got
		got := extractPaidAmountFromText(input); got != want {
			t.Errorf("extractPaidAmountFromText(%q)=%q want %q", input, got, want)
		}
	}
}
