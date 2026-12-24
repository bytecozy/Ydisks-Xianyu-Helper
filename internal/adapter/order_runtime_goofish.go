package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	orderapp "xianyu-go/internal/application/orders"
	"xianyu-go/internal/xianyu/mtop"
)

// orderCloseMTop 是 MTOP 客户端可选实现的卖家关闭订单能力；旧客户端或测试替身未实现时关闭接口返回不可用。
type orderCloseMTop interface {
	CloseOrderBySellerContext(ctx context.Context, cookiesStr, orderID string) (bool, []string, string, error)
}

// CloseOrderBySeller 使用当前账号凭证调用平台卖家关闭订单（mtop.taobao.idle.trade.merchant.close.by.seller），并保存响应 Cookie。
// 平台明确的业务或系统错误、会话失效视为未关闭；传输中断等无法判断平台是否已执行的错误视为结果不确定。
func (r *OrderRuntime) CloseOrderBySeller(ctx context.Context, cookieID, orderID string, userID int64) orderapp.OrderCloseCallResult {
	if r == nil || r.store == nil || r.store.Cookies == nil {
		return orderapp.OrderCloseCallResult{Err: errors.New("订单凭证存储未初始化")}
	}
	// unlock 保护当前账号凭证读取；平台关闭订单开始前必须释放账号锁。
	unlock := r.store.LockAccountCredentials(cookieID)
	// detail、loadErr 保存按账号读取的平台运行凭证及错误。
	detail, loadErr := r.store.Cookies.GetCookiePlatformRuntimeData(ctx, cookieID)
	if loadErr != nil {
		unlock()
		return orderapp.OrderCloseCallResult{Err: loadErr}
	}
	if detail.UserID != userID {
		unlock()
		return orderapp.OrderCloseCallResult{Err: orderapp.ErrForbidden}
	}
	if !hasStoredOrderCredential(detail) {
		unlock()
		return orderapp.OrderCloseCallResult{Err: errors.New("账号 Cookie 为空")}
	}
	// requestCtx、session 保存带 Cookie 快照的平台上下文及响应会话。
	requestCtx, session := withOrderCookieSnapshot(ctx, detail)
	unlock()
	// closer、available 保存当前平台调用客户端的关闭订单能力及是否可用。
	closer, available := r.mtopClient().(orderCloseMTop)
	if !available {
		return orderapp.OrderCloseCallResult{Err: orderapp.ErrOrderCloseUnavailable}
	}
	// success、messages、updatedCookies、callErr 保存平台关闭订单响应。
	success, messages, updatedCookies, callErr := closer.CloseOrderBySellerContext(requestCtx, detail.Value, orderID)
	// value、valueChanged、handled、persistErr 保存响应 Cookie 会话写回结果。
	value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, updatedCookies, userID)
	// result 汇总平台结果；Cookie 写回失败不改变平台关闭结论。
	result := orderapp.OrderCloseCallResult{Success: success, Messages: messages, Err: callErr}
	if persistErr != nil {
		result.Err = errors.Join(callErr, fmt.Errorf("保存关闭订单响应 Cookie Jar: %w", persistErr))
	} else if handled && valueChanged {
		result.RuntimeCookie, result.RuntimeCookieChanged = value, true
	}
	if success || callErr == nil {
		return result
	}
	if mtop.IsSessionExpiredErr(callErr) {
		return result
	}
	// kind、classified 保存平台错误分类及其是否被明确归类。
	if kind, classified := mtop.MTopErrorKindOf(callErr); classified && (kind == mtop.MTopErrorBusiness || kind == mtop.MTopErrorSystem || kind == mtop.MTopErrorTokenExpired) {
		return result
	}
	result.Uncertain = true
	return result
}

// orderRefundMTop 是 MTOP 客户端可选实现的卖家退款列表、核身查询与同意退款能力。
type orderRefundMTop interface {
	FetchRefundListPageContext(ctx context.Context, cookiesStr string, pageNumber, pageSize int) (*mtop.RefundListPage, string, error)
	QueryRefundVerifyContext(ctx context.Context, cookiesStr, refundID string) (*mtop.RefundVerifyQueryResult, string, error)
	AgreeRefundContext(ctx context.Context, cookiesStr, refundID, authToken string) (bool, []string, string, error)
}

// agreeRefundListMaxPages 限制同意退款前扫描卖家退款列表的最大页数。
const agreeRefundListMaxPages = 5

// AgreeRefundBySeller 先查卖家退款列表定位该订单的待处理退款单，校验未发货且有 agreeRefundApply 按钮后调用同意退款。
func (r *OrderRuntime) AgreeRefundBySeller(ctx context.Context, cookieID, orderID string, userID int64) orderapp.RefundAgreeCallResult {
	if r == nil || r.store == nil || r.store.Cookies == nil {
		return orderapp.RefundAgreeCallResult{Err: errors.New("订单凭证存储未初始化")}
	}
	// unlock 保护当前账号凭证读取；平台退款请求开始前必须释放账号锁。
	unlock := r.store.LockAccountCredentials(cookieID)
	// detail、loadErr 保存按账号读取的平台运行凭证及错误。
	detail, loadErr := r.store.Cookies.GetCookiePlatformRuntimeData(ctx, cookieID)
	if loadErr != nil {
		unlock()
		return orderapp.RefundAgreeCallResult{Err: loadErr}
	}
	if detail.UserID != userID {
		unlock()
		return orderapp.RefundAgreeCallResult{Err: orderapp.ErrForbidden}
	}
	if !hasStoredOrderCredential(detail) {
		unlock()
		return orderapp.RefundAgreeCallResult{Err: errors.New("账号 Cookie 为空")}
	}
	// requestCtx、session 保存带 Cookie 快照的平台上下文及响应会话。
	requestCtx, session := withOrderCookieSnapshot(ctx, detail)
	unlock()

	// refundClient、available 保存当前平台客户端的退款接口能力及是否可用。
	refundClient, available := r.mtopClient().(orderRefundMTop)
	if !available {
		return orderapp.RefundAgreeCallResult{Err: orderapp.ErrRefundAgreeUnavailable}
	}

	// currentCookies 保存多步退款请求间流转的最新平面 Cookie。
	currentCookies := detail.Value
	// matched 保存命中的待处理退款申请条目。
	var matched *mtop.RefundItem
	// listErr 保存分页查询退款列表时的错误。
	var listErr error
	// pageNum 是当前扫描的退款列表页码。
	for pageNum := 1; pageNum <= agreeRefundListMaxPages; pageNum++ {
		// page、updated、err 保存当前页退款列表响应、刷新后的 Cookie 及错误。
		page, updated, err := refundClient.FetchRefundListPageContext(requestCtx, currentCookies, pageNum, 20)
		if updated != "" {
			currentCookies = updated
		}
		if err != nil {
			listErr = err
			break
		}
		if page == nil {
			break
		}
		// i 是当前页退款条目的下标。
		for i := range page.Items {
			if page.Items[i].OrderID == orderID {
				// itemCopy 固定命中的退款单副本，避免引用切片元素。
				itemCopy := page.Items[i]
				matched = &itemCopy
				break
			}
		}
		if matched != nil || !page.NextPage || len(page.Items) == 0 {
			break
		}
	}
	if listErr != nil {
		// value、valueChanged、handled、persistErr 保存退款列表响应 Cookie 会话写回结果。
		value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, currentCookies, userID)
		// result 汇总退款列表失败结果。
		result := orderapp.RefundAgreeCallResult{Err: fmt.Errorf("查询退款列表失败: %w", listErr)}
		if persistErr != nil {
			result.Err = errors.Join(result.Err, fmt.Errorf("保存退款列表响应 Cookie Jar: %w", persistErr))
		} else if handled && valueChanged {
			result.RuntimeCookie, result.RuntimeCookieChanged = value, true
		}
		return result
	}
	if matched == nil {
		// value、valueChanged、handled 保存查询完成后 Cookie 会话写回结果。
		value, valueChanged, handled, _ := r.persistCurrentOrderCookieSession(ctx, detail, session, currentCookies, userID)
		// result 标记当前订单无待处理退款申请。
		result := orderapp.RefundAgreeCallResult{
			NotAgreeable: true,
			Err:          errors.New("闲鱼退款列表中未找到该订单的待处理退款申请（请确认买家已发起退款申请）"),
		}
		if handled && valueChanged {
			result.RuntimeCookie, result.RuntimeCookieChanged = value, true
		}
		return result
	}
	if strings.TrimSpace(matched.ConsignTime) != "" {
		return orderapp.RefundAgreeCallResult{
			NotAgreeable: true,
			RefundID:     matched.RefundID,
			Err:          errors.New("闲鱼显示该订单已发货，禁止自动同意退款，请人工处理"),
		}
	}
	if !matched.CanAgree {
		// desc 是退款当前状态的可读说明。
		desc := strings.TrimSpace(matched.RefundStatusDesc)
		if desc == "" {
			desc = matched.RefundStatus
		}
		return orderapp.RefundAgreeCallResult{
			NotAgreeable: true,
			RefundID:     matched.RefundID,
			Err:          fmt.Errorf("该退款当前不允许直接同意（状态：%s）", desc),
		}
	}

	// verifyRes、updatedAfterVerify、verifyErr 保存退款前支付宝核身查询响应、更新后的 Cookie 及错误。
	verifyRes, updatedAfterVerify, verifyErr := refundClient.QueryRefundVerifyContext(requestCtx, currentCookies, matched.RefundID)
	if updatedAfterVerify != "" {
		currentCookies = updatedAfterVerify
	}
	if verifyErr != nil {
		// value、valueChanged、handled、persistErr 保存核身查询响应 Cookie 会话写回结果。
		value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, currentCookies, userID)
		// result 汇总核身查询失败结果。
		result := orderapp.RefundAgreeCallResult{RefundID: matched.RefundID, Err: fmt.Errorf("查询退款核身状态失败: %w", verifyErr)}
		if persistErr != nil {
			result.Err = errors.Join(result.Err, fmt.Errorf("保存退款核身响应 Cookie Jar: %w", persistErr))
		} else if handled && valueChanged {
			result.RuntimeCookie, result.RuntimeCookieChanged = value, true
		}
		return result
	}
	if verifyRes != nil && strings.TrimSpace(verifyRes.VerifyURL) != "" {
		// value、valueChanged、handled、persistErr 保存需要核身时的 Cookie 会话写回结果。
		value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, currentCookies, userID)
		// result 提示需在闲鱼 App 完成支付宝身份核验。
		result := orderapp.RefundAgreeCallResult{
			RefundID: matched.RefundID,
			Err:      fmt.Errorf("闲鱼要求支付宝身份核验，无法自动同意退款，请在闲鱼 App 手动同意（核身链接：%s）", strings.TrimSpace(verifyRes.VerifyURL)),
		}
		if persistErr != nil {
			result.Err = errors.Join(result.Err, fmt.Errorf("保存退款核身响应 Cookie Jar: %w", persistErr))
		} else if handled && valueChanged {
			result.RuntimeCookie, result.RuntimeCookieChanged = value, true
		}
		return result
	}
	// authToken 是免核身场景下平台签发的同意退款令牌。
	authToken := ""
	if verifyRes != nil {
		authToken = strings.TrimSpace(verifyRes.AuthToken)
	}

	// success、messages、updatedCookies、callErr 保存平台同意退款响应。
	success, messages, updatedCookies, callErr := refundClient.AgreeRefundContext(requestCtx, currentCookies, matched.RefundID, authToken)
	// value、valueChanged、handled、persistErr 保存同意退款响应 Cookie 会话写回结果。
	value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, updatedCookies, userID)
	// result 汇总平台同意退款结果。
	result := orderapp.RefundAgreeCallResult{Success: success, RefundID: matched.RefundID, Messages: messages, Err: callErr}
	if persistErr != nil {
		result.Err = errors.Join(callErr, fmt.Errorf("保存同意退款响应 Cookie Jar: %w", persistErr))
	} else if handled && valueChanged {
		result.RuntimeCookie, result.RuntimeCookieChanged = value, true
	}
	if success || callErr == nil {
		return result
	}
	if mtop.IsSessionExpiredErr(callErr) {
		return result
	}
	// kind、classified 保存平台错误分类及其是否被明确归类。
	if kind, classified := mtop.MTopErrorKindOf(callErr); classified && (kind == mtop.MTopErrorBusiness || kind == mtop.MTopErrorSystem || kind == mtop.MTopErrorTokenExpired) {
		return result
	}
	result.Uncertain = true
	return result
}

// orderRateMTop 是 MTOP 客户端可选实现的卖家评价买家能力。
type orderRateMTop interface {
	RateBuyer(ctx context.Context, cookiesStr, tradeID, feedback string) (*mtop.AccountTaskResult, error)
}

// RateBuyerBySeller 使用当前账号凭证调用 mtop.taobao.idle.rate.create 4.0 给买家好评，并保存响应 Cookie。
func (r *OrderRuntime) RateBuyerBySeller(ctx context.Context, cookieID, orderID, feedback string, userID int64) orderapp.OrderRateCallResult {
	if r == nil || r.store == nil || r.store.Cookies == nil {
		return orderapp.OrderRateCallResult{Err: errors.New("订单凭证存储未初始化")}
	}
	// unlock 保护当前账号凭证读取；平台评价请求开始前必须释放账号锁。
	unlock := r.store.LockAccountCredentials(cookieID)
	// detail、loadErr 保存按账号读取的平台运行凭证及错误。
	detail, loadErr := r.store.Cookies.GetCookiePlatformRuntimeData(ctx, cookieID)
	if loadErr != nil {
		unlock()
		return orderapp.OrderRateCallResult{Err: loadErr}
	}
	if detail.UserID != userID {
		unlock()
		return orderapp.OrderRateCallResult{Err: orderapp.ErrForbidden}
	}
	if !hasStoredOrderCredential(detail) {
		unlock()
		return orderapp.OrderRateCallResult{Err: errors.New("账号 Cookie 为空")}
	}
	// requestCtx、session 保存带 Cookie 快照的平台上下文及响应会话。
	requestCtx, session := withOrderCookieSnapshot(ctx, detail)
	unlock()

	// rater、available 保存当前平台客户端的评价买家能力及是否可用。
	rater, available := r.mtopClient().(orderRateMTop)
	if !available {
		return orderapp.OrderRateCallResult{Err: orderapp.ErrOrderRateUnavailable}
	}

	// callRes、callErr 保存平台评价买家接口返回结果与错误。
	callRes, callErr := rater.RateBuyer(requestCtx, detail.Value, orderID, feedback)
	// updatedCookies 保存平台响应中带回的更新 Cookie。
	updatedCookies := ""
	if callRes != nil {
		updatedCookies = callRes.UpdatedCookies
	}
	// value、valueChanged、handled、persistErr 保存评价响应 Cookie 会话写回结果。
	value, valueChanged, handled, persistErr := r.persistCurrentOrderCookieSession(ctx, detail, session, updatedCookies, userID)

	// alreadyRated 表示平台返回该订单已完成过评价。
	alreadyRated := callErr != nil && mtop.IsRateAlreadyRatedErr(callErr)
	// success 表示本次评价成功或已处于已评状态。
	success := alreadyRated || (callErr == nil && callRes != nil && callRes.Success)
	// result 汇总平台评价结论与运行时凭证变化。
	result := orderapp.OrderRateCallResult{
		Success:      success,
		AlreadyRated: alreadyRated,
		Err:          callErr,
	}
	if callRes != nil && callRes.Message != "" {
		result.Messages = []string{callRes.Message}
	}
	if persistErr != nil {
		result.Err = errors.Join(callErr, fmt.Errorf("保存评价买家响应 Cookie Jar: %w", persistErr))
	} else if handled && valueChanged {
		result.RuntimeCookie, result.RuntimeCookieChanged = value, true
	}
	if success || callErr == nil {
		return result
	}
	if mtop.IsRateOrderExpiredErr(callErr) || mtop.IsRateOrderNotRateableErr(callErr) {
		result.NotRateable = true
		return result
	}
	if mtop.IsSessionExpiredErr(callErr) || mtop.IsRiskVerificationErr(callErr) {
		return result
	}
	// kind、classified 保存平台错误分类及其是否被明确归类。
	if kind, classified := mtop.MTopErrorKindOf(callErr); classified && (kind == mtop.MTopErrorBusiness || kind == mtop.MTopErrorSystem || kind == mtop.MTopErrorTokenExpired) {
		return result
	}
	result.Uncertain = true
	return result
}
