package mtopsim

import "strings"

// handleCloseOrderBySeller 执行卖家关闭订单：允许关闭待付款或已付款待发货订单。
// acct 为当前请求认证的卖家账号；data 为 MTOP 请求业务参数。
func (g *Gateway) handleCloseOrderBySeller(acct *account, data map[string]any) ([]string, any) {
	// orderID 优先读取 bizOrderId，缺失时回退 tid。
	orderID := dataString(data, "bizOrderId")
	if orderID == "" {
		orderID = dataString(data, "tid")
	}
	// order 是请求关闭的订单。
	order := g.sellerOrder(acct, orderID)
	if order == nil {
		return failure(RetOrderNotFound)
	}
	if order.Status != OrderWaitPay && order.Status != OrderPendingShip {
		return failure(RetOrderStatusInvalid)
	}
	order.Status = OrderClosed
	return success(map[string]any{})
}

// handleRefundList 返回当前卖家待发货订单的模拟退款申请列表。
// acct 为当前请求认证的卖家账号。
func (g *Gateway) handleRefundList(acct *account, _ map[string]any) ([]string, any) {
	// items 保存匹配当前卖家的模拟退款申请卡片列表。
	items := make([]map[string]any, 0)
	// order 遍历网关订单，筛选当前卖家名下待发货的订单构造退款项。
	for _, order := range g.orders {
		if order.SellerID != acct.UserID || order.Status != OrderPendingShip {
			continue
		}
		items = append(items, map[string]any{
			"commonData":   map[string]any{"orderId": order.ID, "consignTime": ""},
			"refundInfoVO": map[string]any{"refundId": "ref-" + order.ID, "refundStatus": "1", "refundStatusDesc": "退款待处理"},
			"priceVO":      map[string]any{"refundFee": order.Amount},
			"rightVO":      map[string]any{"btnList": []map[string]any{{"code": "agreeRefundApply"}}},
		})
	}
	return success(map[string]any{"data": map[string]any{"items": items, "nextPage": false, "totalCount": len(items)}})
}

// handleRefundVerifyQuery 模拟退款前支付宝核身查询，返回免核身 authToken。
// data 为核身请求参数，必须包含非空 bizId。
func (g *Gateway) handleRefundVerifyQuery(_ *account, data map[string]any) ([]string, any) {
	if dataString(data, "bizId") == "" {
		return failure(RetBadRequest)
	}
	return success(map[string]any{"authToken": "sim-auth-token"})
}

// handleAgreeRefund 执行卖家同意退款：按 ref-<orderID> 定位订单并关闭。
// acct 为当前请求认证的卖家账号；data 为包含 refundId 的 MTOP 业务参数。
func (g *Gateway) handleAgreeRefund(acct *account, data map[string]any) ([]string, any) {
	// refundID 是请求传入的平台退款单号，约定格式为 ref-<orderID>。
	refundID := dataString(data, "refundId")
	// orderID 是剥离前缀后的关联订单编号。
	orderID := strings.TrimPrefix(refundID, "ref-")
	// order 是归属当前卖家的目标订单记录。
	order := g.sellerOrder(acct, orderID)
	if order == nil || refundID == orderID {
		return failure(RetOrderNotFound)
	}
	if order.Status != OrderPendingShip {
		return failure(RetOrderStatusInvalid)
	}
	order.Status = OrderClosed
	return success(map[string]any{})
}
