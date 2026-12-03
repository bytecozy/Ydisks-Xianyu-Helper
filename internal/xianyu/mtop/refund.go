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

type refundVerifyQueryPayload struct {
	BizID       string `json:"bizId"`
	Scene       string `json:"scene"`
	CallBackURL string `json:"callBackUrl"`
}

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
	currentCookies := cookiesStr
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	var lastFailure error
	for attempt := 0; attempt < 4; attempt++ {
		previousCookies := currentCookies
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
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return nil, currentCookies, fmt.Errorf("退款列表 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return nil, currentCookies, err
		}
	}
	return nil, currentCookies, fmt.Errorf("退款列表接口 Token 重试失败: %w", lastFailure)
}

func (c *ClientImpl) fetchRefundListPageOnce(ctx context.Context, cookiesStr string, pageNumber, pageSize int) (*RefundListPage, string, error) {
	hc := c.httpClient()
	endpoint := c.RefundListURL
	if endpoint == "" {
		endpoint = RefundListAPI
	}
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	token := protocol.SignToken(signingCookies)
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	payload := refundListPayload{
		PageNumber:        pageNumber,
		RowsPerPage:       pageSize,
		QueryType:         "refund",
		RefundSearchParam: map[string]string{"queryCode": "ALL"},
	}
	dataBytes, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, cookiesStr, fmt.Errorf("序列化退款列表请求: %w", marshalErr)
	}
	dataVal := string(dataBytes)
	sign := protocol.GenerateSign(t, token, dataVal)
	query := buildRefundMTopQuery("mtop.taobao.idle.merchant.refund.list", t, sign)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, cookiesStr, fmt.Errorf("退款列表请求失败: %w", err)
	}
	defer resp.Body.Close()
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	raw, err := readMTopBody(resp)
	if err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款列表接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	var res struct {
		Ret  []string       `json:"ret"`
		Data map[string]any `json:"data"`
	}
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
	currentCookies := cookiesStr
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	var lastFailure error
	for attempt := 0; attempt < 4; attempt++ {
		previousCookies := currentCookies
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
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return nil, currentCookies, fmt.Errorf("查询退款核身 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return nil, currentCookies, err
		}
	}
	return nil, currentCookies, fmt.Errorf("查询退款核身接口 Token 重试失败: %w", lastFailure)
}

func (c *ClientImpl) queryRefundVerifyOnce(ctx context.Context, cookiesStr, refundID string) (*RefundVerifyQueryResult, string, error) {
	hc := c.httpClient()
	endpoint := c.RefundVerifyQueryURL
	if endpoint == "" {
		endpoint = RefundVerifyQueryAPI
	}
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	token := protocol.SignToken(signingCookies)
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	dataBytes, marshalErr := json.Marshal(refundVerifyQueryPayload{
		BizID:       refundID,
		Scene:       "REFUND_PC",
		CallBackURL: refundManageReferer,
	})
	if marshalErr != nil {
		return nil, cookiesStr, fmt.Errorf("序列化退款核身查询请求: %w", marshalErr)
	}
	dataVal := string(dataBytes)
	sign := protocol.GenerateSign(t, token, dataVal)
	query := buildRefundMTopQuery("mtop.idle.alipay.verify.url.query", t, sign)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, cookiesStr, fmt.Errorf("查询退款核身请求失败: %w", err)
	}
	defer resp.Body.Close()
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	raw, err := readMTopBody(resp)
	if err != nil {
		return nil, updated, c.mtopResponseFailureWithCause("退款核身查询接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	var res struct {
		Ret  []string       `json:"ret"`
		Data map[string]any `json:"data"`
	}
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
	currentCookies := cookiesStr
	if session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	var lastRet []string
	for attempt := 0; attempt < 4; attempt++ {
		previousCookies := currentCookies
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
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return false, ret, currentCookies, fmt.Errorf("同意退款 token 过期且刷新失败: %w", refreshErr)
			}
			if refreshed.UpdatedCookies != "" {
				currentCookies = refreshed.UpdatedCookies
			}
		}
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return false, ret, currentCookies, err
		}
	}
	return false, lastRet, currentCookies, fmt.Errorf("同意退款接口 Token 重试失败: %w", c.mtopResponseFailure("同意退款接口", http.StatusOK, lastRet, "重试次数已耗尽"))
}

func (c *ClientImpl) agreeRefundOnce(ctx context.Context, cookiesStr, refundID, authToken string) (ok bool, ret []string, updatedCookies string, err error) {
	hc := c.httpClient()
	endpoint := c.AgreeRefundURL
	if endpoint == "" {
		endpoint = AgreeRefundAPI
	}
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, refundManageReferer, endpoint)
	token := protocol.SignToken(signingCookies)
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	dataBytes, marshalErr := json.Marshal(agreeRefundPayload{RefundID: refundID, AuthToken: authToken})
	if marshalErr != nil {
		return false, nil, cookiesStr, fmt.Errorf("序列化同意退款请求: %w", marshalErr)
	}
	dataVal := string(dataBytes)
	sign := protocol.GenerateSign(t, token, dataVal)
	query := buildRefundMTopQuery("mtop.taobao.idle.merchant.refund.agree.refund", t, sign)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return false, nil, cookiesStr, err
	}
	setMerchantRefundHeaders(req, requestCookies)
	resp, err := hc.Do(req)
	if err != nil {
		return false, nil, cookiesStr, fmt.Errorf("同意退款请求失败: %w", err)
	}
	defer resp.Body.Close()
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	raw, err := readMTopBody(resp)
	if err != nil {
		return false, nil, updated, c.mtopResponseFailureWithCause("同意退款接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	var res struct {
		Ret []string `json:"ret"`
	}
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

func setMerchantRefundHeaders(req *http.Request, requestCookies string) {
	setCommonHeaders(req, requestCookies)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://seller.goofish.com")
	req.Header.Set("Referer", refundManageReferer)
	req.Header.Set("idle_site_biz_code", "COMMONPRO")
}

func buildRefundMTopQuery(apiName, t, sign string) string {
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
	var b strings.Builder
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

func parseRefundListPage(outer map[string]any) *RefundListPage {
	page := &RefundListPage{}
	if outer == nil {
		return page
	}
	inner, _ := outer["data"].(map[string]any)
	if inner == nil {
		inner = outer
	}
	page.NextPage = parseFlexibleBool(inner["nextPage"])
	page.TotalCount = parseFlexibleInt(inner["totalCount"])
	rawItems, _ := inner["items"].([]any)
	for _, entry := range rawItems {
		itemMap, _ := entry.(map[string]any)
		if itemMap == nil {
			continue
		}
		if parsed, ok := parseRefundItem(itemMap); ok {
			page.Items = append(page.Items, parsed)
		}
	}
	return page
}

func parseRefundItem(raw map[string]any) (RefundItem, bool) {
	commonData, _ := raw["commonData"].(map[string]any)
	refundInfo, _ := raw["refundInfoVO"].(map[string]any)
	priceVO, _ := raw["priceVO"].(map[string]any)
	rightVO, _ := raw["rightVO"].(map[string]any)

	refundID := strings.TrimSpace(firstRefundString(refundInfo["refundId"], raw["refundId"]))
	orderID := strings.TrimSpace(firstRefundString(commonData["orderId"], raw["orderId"]))
	if refundID == "" || orderID == "" {
		return RefundItem{}, false
	}
	consignTime := strings.TrimSpace(firstRefundString(commonData["consignTime"], refundInfo["tradeConsignTime"]))
	canAgree := false
	if rightVO != nil {
		if btns, ok := rightVO["btnList"].([]any); ok {
			for _, b := range btns {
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

func firstRefundString(values ...any) string {
	for _, v := range values {
		if s := strings.TrimSpace(mtopString(v)); s != "" {
			return s
		}
	}
	return ""
}

func extractNestedString(node any, keys ...string) string {
	switch typed := node.(type) {
	case map[string]any:
		for _, key := range keys {
			if raw, exists := typed[key]; exists {
				if s := strings.TrimSpace(mtopString(raw)); s != "" {
					return s
				}
			}
		}
		for _, child := range typed {
			if found := extractNestedString(child, keys...); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := extractNestedString(child, keys...); found != "" {
				return found
			}
		}
	}
	return ""
}

func parseFlexibleBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	}
	return false
}

func parseFlexibleInt(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}
