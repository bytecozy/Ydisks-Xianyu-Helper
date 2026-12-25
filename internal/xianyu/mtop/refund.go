// Package mtop: 卖家退款域 — mtop.taobao.idle.merchant.refund.list 与 mtop.taobao.idle.merchant.refund.agree.refund。
package mtop

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"xianyu-go/internal/xianyu/protocol"
)

const (
	// RefundListAPI 是闲鱼卖家后台退款列表的 MTOP 端点。
	RefundListAPI = "https://h5api.m.goofish.com/h5/mtop.taobao.idle.merchant.refund.list/1.0/"
	// RefundVerifyQueryAPI 是闲鱼卖家退款前查询支付宝核身/授权令牌的 MTOP 端点。
	RefundVerifyQueryAPI = "https://h5api.m.goofish.com/h5/mtop.idle.alipay.verify.url.query/1.0/"
	// AgreeRefundAPI 是闲鱼卖家后台同意退款的 MTOP 端点。
	AgreeRefundAPI = "https://h5api.m.goofish.com/h5/mtop.taobao.idle.merchant.refund.agree.refund/1.0/"
	// refundManageReferer 是卖家后台退款管理页来源地址。
	refundManageReferer = "https://seller.goofish.com/?site=COMMONPRO#/seller-trade/refund-manage"
	// agreeRefundButtonCode 是闲鱼退款列表中允许卖家直接同意退款的操作按钮码。
	agreeRefundButtonCode = "agreeRefundApply"
)

// RefundItem 是退款列表中单条退款申请的结构化摘要。
type RefundItem struct {
	RefundID         string
	OrderID          string
	RefundStatus     string
	RefundStatusDesc string
	ConsignTime      string
	RefundFee        string
	CanAgree         bool
}

// RefundListPage 是一页卖家退款列表。
type RefundListPage struct {
	Items      []RefundItem
	NextPage   bool
	TotalCount int
}

// refundListPayload 是拉取卖家后台退款列表的 MTOP 请求参数。
type refundListPayload struct {
	PageNumber        int               `json:"pageNumber"`
	RowsPerPage       int               `json:"rowsPerPage"`
	QueryType         string            `json:"queryType"`
	RefundSearchParam map[string]string `json:"refundSearchParam"`
}

// RefundVerifyQueryResult 是退款核身查询返回的结构化结果。
type RefundVerifyQueryResult struct {
	VerifyURL string
	AuthToken string
}

// refundVerifyQueryPayload 是查询退款支付宝核身地址与授权令牌的 MTOP 请求参数。
type refundVerifyQueryPayload struct {
	BizID       string `json:"bizId"`
	Scene       string `json:"scene"`
	CallBackURL string `json:"callBackUrl"`
}

// agreeRefundPayload 是卖家后台提交同意退款动作的 MTOP 请求参数。
type agreeRefundPayload struct {
	RefundID  string `json:"refundId"`
	AuthToken string `json:"authToken"`
}

// FetchRefundListPageContext 拉取一页卖家退款列表（mtop.taobao.idle.merchant.refund.list 1.0）。
func (c *ClientImpl) FetchRefundListPageContext(ctx context.Context, cookiesStr string, pageNumber, pageSize int) (*RefundListPage, string, error) {
	if pageNumber < 1 {
		pageNumber = 1
	}
	if pageSize < 1 || pageSize > 50 {
		pageSize = 20
	}
	// currentCookies 跟踪当前账号可用于签名与请求的最新明文 Cookie。
	currentCookies := cookiesStr
	// session 优先同步上下文会话中的最新 Cookie 快照。
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	// lastFailure 保存多轮令牌过期重试耗尽前的最后一次错误。
	var lastFailure error
	// attempt 控制最多 4 轮含令牌刷新重试的请求循环。
	for attempt := 0; attempt < 4; attempt++ {
		// previousCookies 记录本轮调用前的 Cookie 以便检测令牌是否已自动轮换。
		previousCookies := currentCookies
		// page 是解析出的退款列表分页，updated 是平台回写 Cookie，err 是本轮调用错误。
		page, updated, err := c.fetchRefundListPageOnce(ctx, currentCookies, pageNumber, pageSize)
		if updated != "" {
			currentCookies = updated
		}
		if err == nil {
			return page, currentCookies, nil
		}
		if !IsMTopTokenExpiredErr(err) {
			return nil, currentCookies, err
		}
		lastFailure = err
		if attempt == 3 {
			break
		}
		if !mtopTokenCookieChanged(previousCookies, currentCookies) {
			// refreshed 保存显式刷新令牌后的 Cookie 结果，refreshErr 是刷新失败原因。
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return nil, currentCookies, fmt.Errorf("退款列表 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		// err 捕获重试退避期间上下文取消原因。
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return nil, currentCookies, err
		}
	}
	return nil, currentCookies, fmt.Errorf("退款列表接口 Token 重试失败: %w", lastFailure)
}

// fetchRefundListPageOnce 执行单次卖家退款列表 MTOP 请求并解析结果页。
func (c *ClientImpl) fetchRefundListPageOnce(ctx context.Context, cookiesStr string, pageNumber, pageSize int) (*RefundListPage, string, error) {
	// hc 是受账号级节流保护的底层 HTTP 客户端。
	hc := c.httpClient()
	// endpoint 是退款列表接口目标地址，允许测试覆写。
	endpoint := c.RefundListURL
	if endpoint == "" {
		endpoint = RefundListAPI
	}
	// signingCookies 用于生成签名令牌，requestCookies 写入请求 Cookie 头。
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	// token 是当前账号 Cookie 中的 _m_h5_tk 签名令牌。
	token := protocol.SignToken(signingCookies)
	// t 是签名使用的毫秒级时间戳字符串。
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// payload 构造卖家后台退款分页查询请求体。
	payload := refundListPayload{
		PageNumber:        pageNumber,
		RowsPerPage:       pageSize,
		QueryType:         "refund",
		RefundSearchParam: map[string]string{"queryCode": "ALL"},
	}
	// dataBytes 和 marshalErr 保存请求体 JSON 编码结果与错误。
	dataBytes, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, cookiesStr, fmt.Errorf("序列化退款列表请求: %w", marshalErr)
	}
	// dataVal 保存参与签名的 JSON 请求文本。
	dataVal := string(dataBytes)
	// sign 是当前请求的 MTOP 校验签名。
	sign := protocol.GenerateSign(t, token, dataVal)
	// query 保存完整 MTOP 查询参数串。
	query := buildRefundMTopQuery("mtop.taobao.idle.merchant.refund.list", t, sign)
	// req 是带取消上下文的表单 POST 请求，err 是构造失败原因。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	// resp 是网关返回的原始 HTTP 响应，err 是网络传输失败原因。
	resp, err := hc.Do(req)
	if err != nil {
		return nil, cookiesStr, fmt.Errorf("退款列表请求失败: %w", err)
	}
	defer resp.Body.Close()
	// updated 是吸收响应 Set-Cookie 后的最新凭证。
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	// raw 是有上限读取的响应正文，err 是读取或解压失败原因。
	raw, err := readMTopBody(resp)
	if err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款列表接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	// res 解码平台返回的 ret 状态码与 data 业务数据。
	var res struct {
		Ret  []string       `json:"ret"`
		Data map[string]any `json:"data"`
	}
	// err 保存退款列表响应 JSON 解码失败原因。
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款列表接口", resp.StatusCode, nil, "JSON 解析失败", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, updated, c.mtopResponseFailure("退款列表接口", resp.StatusCode, res.Ret, "HTTP 状态异常")
	}
	if !hasMTopSuccess(res.Ret) {
		return nil, updated, c.mtopResponseFailure("退款列表接口", http.StatusOK, res.Ret, "平台业务未确认成功")
	}
	return parseRefundListPage(res.Data), updated, nil
}

// QueryRefundVerifyContext 调用 mtop.idle.alipay.verify.url.query 查询退款是否需要支付宝核身并获取 authToken。
func (c *ClientImpl) QueryRefundVerifyContext(ctx context.Context, cookiesStr, refundID string) (*RefundVerifyQueryResult, string, error) {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" {
		return nil, cookiesStr, fmt.Errorf("查询退款核身缺少 refundId")
	}
	// currentCookies 跟踪当前账号可用于签名与请求的最新明文 Cookie。
	currentCookies := cookiesStr
	// session 优先读取上下文会话中已更新的 Cookie 快照。
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	// lastFailure 保存令牌过期重试耗尽前的最后一次错误。
	var lastFailure error
	// attempt 控制最多 4 轮含令牌刷新的重试循环。
	for attempt := 0; attempt < 4; attempt++ {
		// previousCookies 记录本轮调用前的 Cookie 以便检测令牌是否已自动轮换。
		previousCookies := currentCookies
		// res 是解析出的核身链接或令牌，updated 是回写 Cookie，err 是本轮调用错误。
		res, updated, err := c.queryRefundVerifyOnce(ctx, currentCookies, refundID)
		if updated != "" {
			currentCookies = updated
		}
		if err == nil {
			return res, currentCookies, nil
		}
		if !IsMTopTokenExpiredErr(err) {
			return nil, currentCookies, err
		}
		lastFailure = err
		if attempt == 3 {
			break
		}
		if !mtopTokenCookieChanged(previousCookies, currentCookies) {
			// refreshed 保存刷新令牌后的最新 Cookie，refreshErr 是刷新失败原因。
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return nil, currentCookies, fmt.Errorf("查询退款核身 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		// err 捕获重试等待期间上下文取消原因。
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return nil, currentCookies, err
		}
	}
	return nil, currentCookies, fmt.Errorf("查询退款核身接口 Token 重试失败: %w", lastFailure)
}

// queryRefundVerifyOnce 执行单次退款核身查询 MTOP 请求并提取核身链接与授权令牌。
func (c *ClientImpl) queryRefundVerifyOnce(ctx context.Context, cookiesStr, refundID string) (*RefundVerifyQueryResult, string, error) {
	// hc 是受账号级节流保护的底层 HTTP 客户端。
	hc := c.httpClient()
	// endpoint 是退款核身查询接口地址，允许测试覆写。
	endpoint := c.RefundVerifyQueryURL
	if endpoint == "" {
		endpoint = RefundVerifyQueryAPI
	}
	// signingCookies 用于计算签名，requestCookies 写入请求 Cookie 头。
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	// token 是当前账号的 _m_h5_tk 签名令牌。
	token := protocol.SignToken(signingCookies)
	// t 是签名使用的毫秒级时间戳文本。
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// dataBytes 和 marshalErr 保存核身查询载荷序列化结果与错误。
	dataBytes, marshalErr := json.Marshal(refundVerifyQueryPayload{
		BizID:       refundID,
		Scene:       "REFUND_PC",
		CallBackURL: refundManageReferer,
	})
	if marshalErr != nil {
		return nil, cookiesStr, fmt.Errorf("序列化退款核身查询请求: %w", marshalErr)
	}
	// dataVal 保存参与签名的 JSON 请求文本。
	dataVal := string(dataBytes)
	// sign 是本次核身查询请求的 MTOP 校验签名。
	sign := protocol.GenerateSign(t, token, dataVal)
	// query 保存拼接后的 MTOP 查询参数串。
	query := buildRefundMTopQuery("mtop.idle.alipay.verify.url.query", t, sign)
	// req 是带取消上下文的表单 POST 请求，err 是构造失败原因。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	// resp 是网关返回的 HTTP 响应，err 是网络传输失败原因。
	resp, err := hc.Do(req)
	if err != nil {
		return nil, cookiesStr, fmt.Errorf("查询退款核身请求失败: %w", err)
	}
	defer resp.Body.Close()
	// updated 是吸收响应 Set-Cookie 后的最新凭证。
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	// raw 是有上限读取的响应正文，err 是读取或解压失败原因。
	raw, err := readMTopBody(resp)
	if err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款核身查询接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	// res 解码平台返回的 ret 状态码与核身数据对象。
	var res struct {
		Ret  []string       `json:"ret"`
		Data map[string]any `json:"data"`
	}
	// err 保存核身查询响应 JSON 解码失败原因。
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款核身查询接口", resp.StatusCode, nil, "JSON 解析失败", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, updated, c.mtopResponseFailure("退款核身查询接口", resp.StatusCode, res.Ret, "HTTP 状态异常")
	}
	if !hasMTopSuccess(res.Ret) {
		return nil, updated, c.mtopResponseFailure("退款核身查询接口", http.StatusOK, res.Ret, "平台业务未确认成功")
	}
	return &RefundVerifyQueryResult{
		VerifyURL: extractNestedString(res.Data, "verifyUrl", "verificationUrl"),
		AuthToken: extractNestedString(res.Data, "authToken", "token"),
	}, updated, nil
}

// AgreeRefundContext 调用 mtop.taobao.idle.merchant.refund.agree.refund 同意买家退款申请。
func (c *ClientImpl) AgreeRefundContext(ctx context.Context, cookiesStr, refundID, authToken string) (ok bool, ret []string, updatedCookies string, err error) {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" {
		return false, nil, cookiesStr, fmt.Errorf("同意退款缺少 refundId")
	}
	authToken = strings.TrimSpace(authToken)
	// currentCookies 跟踪当前账号可用于签名与请求的最新明文 Cookie。
	currentCookies := cookiesStr
	// session 优先同步上下文会话中的最新 Cookie 快照。
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	// lastRet 记录最后一轮平台返回的原始 ret 数组。
	var lastRet []string
	// attempt 控制最多 4 轮仅针对网关令牌过期的重签重试。
	for attempt := 0; attempt < 4; attempt++ {
		// previousCookies 记录本轮调用前的 Cookie 以便检测令牌是否已轮换。
		previousCookies := currentCookies
		// ok、ret、updated 和 requestErr 保存单次同意退款调用的业务与传输结果。
		ok, ret, updated, requestErr := c.agreeRefundOnce(ctx, currentCookies, refundID, authToken)
		if requestErr != nil {
			if !IsMTopTokenExpiredErr(requestErr) {
				return false, ret, currentCookies, requestErr
			}
			lastRet = mtopErrorRet(requestErr)
		} else {
			lastRet = ret
			if updated != "" {
				currentCookies = updated
			}
			if ok {
				return true, ret, currentCookies, nil
			}
			requestErr = c.mtopResponseFailure("同意退款接口", http.StatusOK, ret, "平台业务未确认成功")
			if !IsMTopTokenExpiredErr(requestErr) {
				return false, ret, currentCookies, requestErr
			}
		}
		if updated != "" {
			currentCookies = updated
		}
		if attempt == 3 {
			break
		}
		if !mtopTokenCookieChanged(previousCookies, currentCookies) {
			// refreshed 保存刷新令牌后的新 Cookie，refreshErr 是刷新失败原因。
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return false, ret, currentCookies, fmt.Errorf("同意退款 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		// err 捕获重试退避期间上下文取消原因。
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return false, ret, currentCookies, err
		}
	}
	return false, lastRet, currentCookies, fmt.Errorf("同意退款接口 Token 重试失败: %w", c.mtopResponseFailure("同意退款接口", http.StatusOK, lastRet, "重试次数已耗尽"))
}

// agreeRefundOnce 执行单次卖家同意退款 MTOP 请求并返回是否成功及平台 ret。
func (c *ClientImpl) agreeRefundOnce(ctx context.Context, cookiesStr, refundID, authToken string) (ok bool, ret []string, updatedCookies string, err error) {
	// hc 是受账号级节流保护的底层 HTTP 客户端。
	hc := c.httpClient()
	// endpoint 是同意退款接口目标地址，允许测试覆写。
	endpoint := c.AgreeRefundURL
	if endpoint == "" {
		endpoint = AgreeRefundAPI
	}
	// signingCookies 用于计算签名，requestCookies 写入请求 Cookie 头。
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	// token 是当前账号的 _m_h5_tk 签名令牌。
	token := protocol.SignToken(signingCookies)
	// t 是签名使用的毫秒级时间戳文本。
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// dataBytes 和 marshalErr 保存同意退款请求载荷序列化结果与错误。
	dataBytes, marshalErr := json.Marshal(agreeRefundPayload{RefundID: refundID, AuthToken: authToken})
	if marshalErr != nil {
		return false, nil, cookiesStr, fmt.Errorf("序列化同意退款请求: %w", marshalErr)
	}
	// dataVal 保存参与签名的 JSON 请求文本。
	dataVal := string(dataBytes)
	// sign 是本次同意退款请求的 MTOP 校验签名。
	sign := protocol.GenerateSign(t, token, dataVal)
	// query 保存完整 MTOP 查询参数串。
	query := buildRefundMTopQuery("mtop.taobao.idle.merchant.refund.agree.refund", t, sign)
	// req 是带取消上下文的表单 POST 请求，err 是构造失败原因。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return false, nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	// resp 是网关返回的原始 HTTP 响应，err 是网络传输失败原因。
	resp, err := hc.Do(req)
	if err != nil {
		return false, nil, cookiesStr, fmt.Errorf("同意退款请求失败: %w", err)
	}
	defer resp.Body.Close()
	// updated 是吸收响应 Set-Cookie 后的最新凭证。
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	// raw 是有上限读取的响应正文，err 是读取或解压失败原因。
	raw, err := readMTopBody(resp)
	if err != nil {
		return false, nil, updated, c.mtopResponseFailureWithCause("同意退款接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	// res 解码平台返回的顶层 ret 状态码数组。
	var res struct {
		Ret []string `json:"ret"`
	}
	// err 保存同意退款响应 JSON 解码失败原因。
	if err := json.Unmarshal(raw, &res); err != nil {
		return false, nil, updated, c.mtopResponseFailureWithCause("同意退款接口", resp.StatusCode, nil, "JSON 解析失败", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return false, res.Ret, updated, c.mtopResponseFailure("同意退款接口", resp.StatusCode, res.Ret, "HTTP 状态异常")
	}
	if hasMTopSuccess(res.Ret) {
		return true, res.Ret, updated, nil
	}
	return false, res.Ret, updated, nil
}

// setMerchantRefundHeaders 为卖家后台退款域请求设置 Origin、Referer 及站点业务头。
func setMerchantRefundHeaders(req *http.Request, requestCookies string) {
	setCommonHeaders(req, requestCookies)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://seller.goofish.com")
	req.Header.Set("Referer", refundManageReferer)
	req.Header.Set("idle_site_biz_code", "COMMONPRO")
}

// buildRefundMTopQuery 按固定顺序拼装卖家退款域 MTOP 请求的 URL 查询参数。
func buildRefundMTopQuery(apiName, t, sign string) string {
	// parts 按协议顺序定义退款域 MTOP 公共查询键值。
	parts := [][2]string{
		{"jsv", "2.7.2"},
		{"appKey", protocol.SignAppKey},
		{"t", t},
		{"sign", sign},
		{"v", "1.0"},
		{"type", "json"},
		{"accountSite", "xianyu"},
		{"dataType", "json"},
		{"timeout", "20000"},
		{"api", apiName},
		{"sessionOption", "AutoLoginOnly"},
		{"valueType", "string"},
	}
	// b 累积拼接最终的 URL 查询字符串。
	var b strings.Builder
	// i 是当前参数索引，p 是对应的键值二元组。
	for i, p := range parts {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p[0])
		b.WriteByte('=')
		b.WriteString(p[1])
	}
	return b.String()
}

// parseRefundListPage 将退款列表原始 data 节点解析为结构化分页结果。
func parseRefundListPage(outer map[string]any) *RefundListPage {
	// page 保存本页解析后的退款列表和翻页元数据。
	page := &RefundListPage{}
	if outer == nil {
		return page
	}
	// inner 优先兼容嵌套 data.data 结构，不存在时直接读取顶层节点。
	inner, _ := outer["data"].(map[string]any)
	if inner == nil {
		inner = outer
	}
	page.NextPage = parseFlexibleBool(inner["nextPage"])
	page.TotalCount = parseFlexibleInt(inner["totalCount"])
	// rawItems 读取退款列表条目数组。
	rawItems, _ := inner["items"].([]any)
	// entry 遍历原始条目并解析有效的退款单。
	for _, entry := range rawItems {
		// itemMap 保存单条退款申请的原始键值对象。
		itemMap, _ := entry.(map[string]any)
		if itemMap == nil {
			continue
		}
		// parsed 和 ok 保存解析后的退款项及其有效性。
		if parsed, ok := parseRefundItem(itemMap); ok {
			page.Items = append(page.Items, parsed)
		}
	}
	return page
}

// parseRefundItem 从单条退款列表卡片中提取退款单号、订单号、发货时间与可同意按钮状态。
func parseRefundItem(raw map[string]any) (RefundItem, bool) {
	// commonData 保存订单号与发货时间等通用订单字段。
	commonData, _ := raw["commonData"].(map[string]any)
	// refundInfo 保存退款单号及退款状态字段。
	refundInfo, _ := raw["refundInfoVO"].(map[string]any)
	// priceVO 保存退款金额展示字段。
	priceVO, _ := raw["priceVO"].(map[string]any)
	// rightVO 保存卖家当前可执行的操作按钮列表。
	rightVO, _ := raw["rightVO"].(map[string]any)

	// refundID 提取平台退款单号。
	refundID := strings.TrimSpace(firstRefundString(refundInfo["refundId"], raw["refundId"]))
	// orderID 提取关联的闲鱼订单号。
	orderID := strings.TrimSpace(firstRefundString(commonData["orderId"], raw["orderId"]))
	if refundID == "" || orderID == "" {
		return RefundItem{}, false
	}
	// consignTime 提取订单发货时间文本，非空表示该订单已发货。
	consignTime := strings.TrimSpace(firstRefundString(commonData["consignTime"], refundInfo["tradeConsignTime"]))
	// canAgree 标记按钮列表中是否包含允许卖家直接同意退款的动作码。
	canAgree := false
	if rightVO != nil {
		// btns 和 ok 提取卖家可执行按钮数组。
		if btns, ok := rightVO["btnList"].([]any); ok {
			// b 遍历按钮配置项查找 agreeRefundApply 动作码。
			for _, b := range btns {
				// btnMap 是单个按钮节点的键值映射。
				btnMap, _ := b.(map[string]any)
				if btnMap != nil && strings.TrimSpace(mtopString(btnMap["code"])) == agreeRefundButtonCode {
					canAgree = true
					break
				}
			}
		}
	}
	return RefundItem{
		RefundID:         refundID,
		OrderID:          orderID,
		RefundStatus:     strings.TrimSpace(firstRefundString(refundInfo["refundStatus"], commonData["refundStatus"])),
		RefundStatusDesc: strings.TrimSpace(mtopString(refundInfo["refundStatusDesc"])),
		ConsignTime:      consignTime,
		RefundFee:        strings.TrimSpace(mtopString(priceVO["refundFee"])),
		CanAgree:         canAgree,
	}, true
}

// firstRefundString 从多个候选值中返回首个非空白的字符串表示。
func firstRefundString(values ...any) string {
	// v 遍历候选字段值。
	for _, v := range values {
		// s 是去除首尾空白后的字符串转换结果。
		if s := strings.TrimSpace(mtopString(v)); s != "" {
			return s
		}
	}
	return ""
}

// extractNestedString 递归检索嵌套 JSON 对象或数组，返回首个匹配指定键名的非空文本。
func extractNestedString(node any, keys ...string) string {
	// typed 按当前 JSON 节点类型分派对象或数组递归搜索。
	switch typed := node.(type) {
	case map[string]any:
		// key 按优先级检查当前对象中是否直接存在目标字段。
		for _, key := range keys {
			// raw 和 exists 提取命中键名对应的原始值。
			if raw, exists := typed[key]; exists {
				// s 是去除首尾空白后的字段字符串值。
				if s := strings.TrimSpace(mtopString(raw)); s != "" {
					return s
				}
			}
		}
		// child 递归检查当前对象的所有子节点。
		for _, child := range typed {
			// found 保存子节点中命中的首个非空字符串。
			if found := extractNestedString(child, keys...); found != "" {
				return found
			}
		}
	case []any:
		// child 递归检查数组中的各个元素节点。
		for _, child := range typed {
			// found 保存数组元素中命中的首个非空字符串。
			if found := extractNestedString(child, keys...); found != "" {
				return found
			}
		}
	}
	return ""
}

// parseFlexibleBool 将平台可能以布尔、数字或字符串形式返回的开关统一转为 bool。
func parseFlexibleBool(value any) bool {
	// v 按实际动态类型解析布尔语义。
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		// s 是归一化为小写且去空白后的字符串开关文本。
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}

// parseFlexibleInt 将平台可能以浮点数、整数或数字字符串返回的计数字段统一转为 int。
func parseFlexibleInt(value any) int {
	// v 按实际动态类型解析整数值。
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		// n 保存字符串解析出的整数结果，无法解析时回落为 0。
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}
