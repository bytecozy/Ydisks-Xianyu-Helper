// Package mtop: 订单详情域 — mtop.idle.web.trade.order.detail 调用与重试。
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

	"xianyu-go/internal/orderspec"
	"xianyu-go/internal/xianyu/protocol"
)

// OrderDetailResult 是订单详情接口中自动发货与状态刷新需要的字段。
type OrderDetailResult struct {
	// Quantity 是平台返回的成交数量。
	Quantity string
	// SpecName 是平台返回的规格名称。
	SpecName string
	// SpecValue 是平台返回的规格值。
	SpecValue string
	// OrderStatus 是结合平台中文状态与数字状态码解析出的订单状态。
	OrderStatus string
	// RawOrderStatus 是 utArgs.orderStatus 原始取值，用于日志诊断。
	RawOrderStatus string
	// PlatformTitle 是平台页面主标题（utArgs.orderMainTitle 或 orderStatusVO.orderStatusInfo.title）。
	PlatformTitle string
	// PlatformStatusName 是平台状态说明文案（utArgs.orderStatusName）。
	PlatformStatusName string
	// ItemStatus 是商品节点附带的交易子状态标签（如“退款中”）。
	ItemStatus string
	// Amount 是订单实付金额。
	Amount string
	// UpdatedCookies 是本次请求吸收的更新 Cookie。
	UpdatedCookies string
	// HasRefund 表示平台把已完成的订单标注为“交易成功，有退款”，不改变 OrderStatus。
	HasRefund bool
	// RefundAmount 是平台给出的已退金额（元，不含货币符号）；HasRefund 为真而本字段为空表示金额未知。
	RefundAmount string
}

// FetchOrderDetail 用 ctx 和 cookiesStr 获取 orderID 的成交详情；c 仅在 Token 过期时刷新并重试一次。
// 返回详情或平台错误；明确 Session 失效和风控立即交给上层，禁止以账号续期恢复普通 Token。
func (c *ClientImpl) FetchOrderDetail(ctx context.Context, cookiesStr, orderID string) (*OrderDetailResult, error) {
	// currentCookies 保存本次请求及 Token 刷新后的凭证，不向诊断输出明文。
	currentCookies := cookiesStr
	if // session 提供调用方持有的最新 Cookie 快照。
	session := cookieSessionFromContext(ctx); session != nil {
		currentCookies, _, _ = session.State()
	}
	// attempt 限制详情端点最多两次请求，刷新失败或再次过期立即结束。
	for attempt := 0; ; attempt++ {
		// previousCookies 用于判断响应本身是否已经轮换签名 Token。
		previousCookies := currentCookies
		// result、ret、updated、err 保存当前详情、平台状态、响应 Cookie 和错误。
		result, ret, updated, err := c.fetchOrderDetailOnce(ctx, currentCookies, orderID)
		currentCookies = updated
		if err == nil && result != nil {
			result.UpdatedCookies = currentCookies
			c.logInfo("订单详情状态解析",
				"order_id", orderID,
				"order_status", result.OrderStatus,
				"raw_status", result.RawOrderStatus,
				"platform_title", result.PlatformTitle,
				"platform_status_name", result.PlatformStatusName,
				"item_status", result.ItemStatus,
			)
			return result, nil
		}
		if err == nil {
			err = c.mtopResponseFailure("订单详情接口", http.StatusOK, ret, "")
		}
		if attempt > 0 || !IsMTopTokenExpiredErr(err) {
			return nil, err
		}
		if !mtopTokenCookieChanged(previousCookies, currentCookies) {
			// refreshed、refreshErr 保存既有 Token 刷新结果；Session 错误保持原分类向上传递。
			refreshed, refreshErr := c.RefreshTokenContext(ctx, currentCookies)
			if refreshErr != nil {
				return nil, fmt.Errorf("订单详情 Token 刷新失败: %w", refreshErr)
			}
			currentCookies = refreshed.UpdatedCookies
		}
	}
}

// fetchOrderDetailOnce 封装fetch订单DetailOnce业务协调。
func (c *ClientImpl) fetchOrderDetailOnce(ctx context.Context, cookiesStr, orderID string) (*OrderDetailResult, []string, string, error) {
	// hc 用于本次流程后续判断的hc
	hc := c.httpClient()
	// endpoint 用于本次流程后续判断的endpoint
	endpoint := c.OrderDetailURL
	if endpoint == "" {
		endpoint = OrderDetailAPI
	}
	// documentURL 用于本次流程后续判断的documentURL
	documentURL := "https://www.goofish.com/order-detail?orderId=" + url.QueryEscape(orderID) + "&role=seller"
	// signingCookies、requestCookies 用于本次流程后续判断的signingCookies、requestCookies
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, documentURL, endpoint)
	// t 用于本次流程后续判断的t
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// dataVal 用于本次流程后续判断的数据Val
	dataVal := `{"tid":"` + orderID + `"}`
	// sign 用于本次流程后续判断的sign
	sign := protocol.GenerateSign(t, protocol.SignToken(signingCookies), dataVal)
	// req、err 用于本次流程后续判断的req、err
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+buildOrderDetailQuery(t, sign), strings.NewReader("data="+url.QueryEscape(dataVal)))
	if err != nil {
		return nil, nil, cookiesStr, err
	}
	setCommonHeaders(req, requestCookies)
	req.Header.Set("Referer", documentURL)
	// resp、err 用于本次流程后续判断的resp、err
	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, cookiesStr, fmt.Errorf("订单详情请求失败: %w", err)
	}
	defer resp.Body.Close()
	// updated 用于本次流程后续判断的updated
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	// raw、err 用于本次流程后续判断的raw、err
	raw, err := readMTopBody(resp)
	if err != nil {
		return nil, nil, updated, c.mtopResponseFailureWithCause("订单详情接口", resp.StatusCode, nil, "读取响应失败", err)
	}
	// decoded 用于本次流程后续判断的decoded
	var decoded struct {
		Ret  []string       `json:"ret"`
		Data map[string]any `json:"data"`
	}
	if // err 用于本次流程后续判断的err
	err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, nil, updated, c.mtopResponseFailureWithCause("订单详情接口", resp.StatusCode, nil, "JSON 解析失败", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, decoded.Ret, updated, c.mtopResponseFailure("订单详情接口", resp.StatusCode, decoded.Ret, "HTTP 状态异常")
	}
	if !hasMTopSuccess(decoded.Ret) {
		return nil, decoded.Ret, updated, nil
	}
	// result 保存从订单详情响应中递归归一出的业务字段；递归兼容组件数组、对象和嵌套 JSON 文本。
	result := parseOrderDetailData(decoded.Data)
	return result, decoded.Ret, updated, nil
}

// parseOrderDetailData 从订单详情响应的任意已解码节点中提取数量、金额、状态和成交规格。
// 平台会在不同账号、订单状态和页面版本下改变 components 的容器类型或嵌套层级，
// 因此这里不能只断言固定的 []any + orderInfoVO 结构。
func parseOrderDetailData(data map[string]any) *OrderDetailResult {
	// result 保存递归扫描得到的订单详情字段；平台未返回 buyAmount 时数量保持为空，由调用方决定是否可靠，绝不默认成 1。
	result := &OrderDetailResult{}
	collectOrderDetailData(data, result, 0)
	result.OrderStatus = ResolveOrderDetailStatus(result.RawOrderStatus, result.ItemStatus, result.PlatformTitle, result.PlatformStatusName)
	result.HasRefund, result.RefundAmount = parseOrderDetailRefund(data)
	return result
}

// ResolveOrderDetailStatus 结合平台展示文案与原始状态码解析订单状态。
// 闲鱼详情接口的 utArgs.orderStatus 数字码在退款/维权子状态下容易与历史猜测表漂移（如 8=买家申请退款、11=卖家拒退/客服介入），
// 因此当响应中存在明确的中文状态标签时优先按语义判定，缺失时再回退原始状态码。
func ResolveOrderDetailStatus(rawCode, itemStatus, mainTitle, statusName string) string {
	// trimmedItemStatus 是商品卡片上的子状态标签（进行中退款固定为“退款中”）。
	trimmedItemStatus := strings.TrimSpace(itemStatus)
	if trimmedItemStatus != "" {
		if resolved := /* resolved 是按商品子状态判定出的规范状态。 */ classifyOrderDetailText(trimmedItemStatus); resolved != "" {
			return resolved
		}
	}
	// candidate 是按优先级排列的平台状态展示文本。
	for _, candidate := range []string{strings.TrimSpace(mainTitle), strings.TrimSpace(statusName)} {
		if candidate == "" {
			continue
		}
		if resolved := /* resolved 是按平台主标题或状态说明判定出的规范状态。 */ classifyOrderDetailText(candidate); resolved != "" {
			return resolved
		}
	}
	return strings.TrimSpace(rawCode)
}

// classifyOrderDetailText 根据闲鱼订单详情中的明确中文状态文案映射到规范订单状态；无法确定时返回空串。
func classifyOrderDetailText(text string) string {
	// normalized 去除首尾空白，保留原文语义匹配。
	normalized := strings.TrimSpace(text)
	if normalized == "" {
		return ""
	}
	// rules 按优先级列出闲鱼中文状态关键词与对应规范状态（终态优先于进行中退款，避免“交易关闭/交易成功，有退款”被误判）。
	rules := []struct {
		status string
		tokens []string
	}{
		{status: "cancelled", tokens: []string{"交易关闭", "已关闭", "退款成功", "已退款", "关闭了这笔交易", "取消了订单"}},
		{status: "completed", tokens: []string{"交易成功", "已完成", "买家已确认收货"}},
		{status: "refunding", tokens: []string{"退款中", "退货中", "维权中", "申请退款", "待处理退款", "退款待处理", "确认退款协议", "不同意退款", "拒绝退款", "等待买家修改", "等待买家退货", "客服介入", "小二介入"}},
		{status: "shipped", tokens: []string{"已发货", "待买家确认收货", "还没确认收货", "待收货"}},
		{status: "pending_ship", tokens: []string{"待发货", "等待卖家发货", "已付款"}},
		{status: "processing", tokens: []string{"待付款", "等待买家付款", "处理中"}},
	}
	// rule 表示当前检查的状态分类规则。
	for _, rule := range rules {
		// token 表示当前匹配的平台中文状态关键词。
		for _, token := range rule.tokens {
			if strings.Contains(normalized, token) {
				return rule.status
			}
		}
	}
	return ""
}

// collectOrderDetailData 递归扫描订单详情节点，并把识别出的字段合并到结果中。
// depth 限制异常响应的递归深度，避免平台返回异常嵌套时消耗失控。
func collectOrderDetailData(node any, result *OrderDetailResult, depth int) {
	if result == nil || depth > 12 {
		return
	}
	// value 保存当前响应节点的具体 JSON 类型，便于兼容对象、数组和二次编码文本。
	switch value := node.(type) {
	case map[string]any:
		// utArgs 保存平台订单状态的容器；各状态字段只接受第一个非空结果。
		if utArgs, ok := value["utArgs"].(map[string]any); ok {
			if result.RawOrderStatus == "" {
				result.RawOrderStatus = strings.TrimSpace(mtopString(utArgs["orderStatus"]))
			}
			if result.PlatformTitle == "" {
				result.PlatformTitle = strings.TrimSpace(mtopString(utArgs["orderMainTitle"]))
			}
			if result.PlatformStatusName == "" {
				result.PlatformStatusName = strings.TrimSpace(mtopString(utArgs["orderStatusName"]))
			}
		}
		// orderStatusInfo 保存订单状态栏标题，作为 utArgs.orderMainTitle 缺失时的兜底。
		if statusInfo, ok := value["orderStatusInfo"].(map[string]any); ok && result.PlatformTitle == "" {
			result.PlatformTitle = strings.TrimSpace(mtopString(statusInfo["title"]))
		}
		// itemInfo 保存平台订单商品节点；无论其位于 orderInfoVO 还是其他组件下都尝试解析。
		if itemInfo, ok := value["itemInfo"]; ok {
			mergeOrderDetailItem(itemInfo, result)
		}
		// 当前节点本身可能就是订单商品节点，兼容平台去掉 itemInfo 包装的返回形状。
		if isOrderDetailItemNode(value) {
			mergeOrderDetailItem(value, result)
		}
		// priceInfo 保存订单金额节点；金额只接受第一个非空结果，避免其他展示价格覆盖成交价。
		if priceInfo, ok := value["priceInfo"].(map[string]any); ok && result.Amount == "" {
			// amount、ok 保存成交金额节点及其类型判断结果。
			if amount, ok := priceInfo["amount"].(map[string]any); ok {
				result.Amount = mtopString(amount["value"])
			}
		}
		// key、child 表示当前对象的字段名和子节点；对象形状不固定时继续向下扫描。
		for key, child := range value {
			if key == "priceInfo" || key == "utArgs" {
				continue
			}
			collectOrderDetailData(child, result, depth+1)
		}
	case []any:
		// child 表示组件数组中的一个响应节点。
		for _, child := range value {
			collectOrderDetailData(child, result, depth+1)
		}
	case string:
		// text 保存可能由平台二次编码的 JSON 文本；普通展示文本不参与递归解析。
		text := strings.TrimSpace(value)
		if len(text) < 2 || (text[0] != '{' && text[0] != '[') || !json.Valid([]byte(text)) {
			return
		}
		// decoded 保存二次编码 JSON 解码后的节点。
		var decoded any
		// err 保存二次编码 JSON 的解析错误；解析失败时忽略普通展示文本。
		if err := json.Unmarshal([]byte(text), &decoded); err == nil {
			collectOrderDetailData(decoded, result, depth+1)
		}
	}
}

// mergeOrderDetailItem 从单个订单商品节点合并数量和规格字段。
func mergeOrderDetailItem(node any, result *OrderDetailResult) {
	// itemInfo、ok 保存当前商品节点及其类型判断结果。
	itemInfo, ok := node.(map[string]any)
	if !ok || result == nil {
		return
	}
	// quantity 保存当前商品节点中的购买数量；非空值覆盖较早的缺省值。
	if quantity := mtopString(itemInfo["buyAmount"]); quantity != "" {
		result.Quantity = quantity
	}
	// itemStatus 保存商品节点上的退款中子状态标签，避免被数字状态码误判。
	if itemStatus := strings.TrimSpace(mtopString(itemInfo["status"])); itemStatus != "" && result.ItemStatus == "" {
		result.ItemStatus = itemStatus
	}
	// specName、specValue 保存当前商品节点归一后的完整成交规格。
	specName, specValue := orderSpecFromItemInfo(itemInfo)
	if specName != "" && specValue != "" {
		result.SpecName, result.SpecValue = preferOrderSpecCandidate(result.SpecName, result.SpecValue, specName, specValue)
	}
}

// isOrderDetailItemNode 判断对象是否包含订单商品或 SKU 字段，避免把任意业务对象误当成商品节点。
func isOrderDetailItemNode(node map[string]any) bool {
	// key 表示订单详情商品节点支持的字段名。
	for _, key := range []string{
		"buyAmount", "specName", "specValue", "spec_name", "spec_value",
		"skuName", "skuValue", "sku_name", "sku_value", "propName", "propValue",
		"propertyName", "propertyValue", "skuText", "sku_text", "specText", "spec_text",
		"skuDesc", "skuDescText", "skuProperties", "sku_properties", "skuProps", "sku_props",
		"specProperties", "spec_props", "skuInfo", "sku_info", "specInfo", "spec_info", "sku",
	} {
		// ok 标识当前对象是否包含一个可解析的商品或 SKU 字段。
		if _, ok := node[key]; ok {
			return true
		}
	}
	return false
}

// orderSpecFromItemInfo 从订单商品信息中提取自动发货需要的规格名称和值。
// 闲鱼不同商品类型可能返回 specName/specValue，也可能把规格放在 skuInfo 或 skuText 中；
// 统一在 MTOP 边界归一，避免自动化层被平台响应形状耦合。
func orderSpecFromItemInfo(itemInfo map[string]any) (string, string) {
	if itemInfo == nil {
		return "", ""
	}
	// pair 表示平台返回的规格名称字段与规格值字段候选组合。
	partialName, partialValue := "", ""
	// bestName、bestValue 保存所有响应形状中维度最完整的规格结果。
	bestName, bestValue := "", ""
	for /* pair 表示平台规格名称和值字段的一组候选键。 */ _, pair := range [][2]string{
		{"specName", "specValue"},
		{"spec_name", "spec_value"},
		{"skuName", "skuValue"},
		{"sku_name", "sku_value"},
		{"propName", "propValue"},
		{"propertyName", "propertyValue"},
	} {
		// specName、specValue 保存当前候选组合解析出的规格字段。
		specName := strings.TrimSpace(mtopString(itemInfo[pair[0]]))
		// specValue 保存当前候选组合解析出的规格值。
		specValue := strings.TrimSpace(mtopString(itemInfo[pair[1]]))
		if specName != "" || specValue != "" {
			if specName != "" && specValue != "" {
				bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, specName, specValue)
				continue
			}
			if partialName == "" && partialValue == "" {
				partialName, partialValue = specName, specValue
			}
		}
	}
	// key 表示可能承载“规格名:规格值”组合文本的平台字段名。
	for _, key := range []string{"skuText", "sku_text", "specText", "spec_text", "skuDesc", "skuDescText"} {
		// specName、specValue 保存组合规格文本拆分后的名称和值。
		specName, specValue := splitOrderSpecText(mtopString(itemInfo[key]))
		if specName != "" || specValue != "" {
			if specName != "" && specValue != "" {
				bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, specName, specValue)
				continue
			}
			if partialName == "" && partialValue == "" {
				partialName, partialValue = specName, specValue
			}
		}
	}
	// key 表示可能承载结构化多 SKU 规格数组的平台字段名。
	for _, key := range []string{"skuProperties", "sku_properties", "skuProps", "sku_props", "specProperties", "spec_props"} {
		// specName、specValue、ok 保存结构化规格数组的归一结果及是否存在完整规格对。
		specName, specValue, ok := orderSpecsFromList(itemInfo[key])
		if ok {
			bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, specName, specValue)
		}
	}
	// key 表示可能嵌套规格对象的平台字段名。
	for _, key := range []string{"skuInfo", "sku_info", "specInfo", "spec_info", "sku"} {
		// specName、specValue、ok 保存嵌套数组规格的归一结果及是否存在完整规格对。
		specName, specValue, ok := orderSpecsFromList(itemInfo[key])
		if ok {
			bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, specName, specValue)
			continue
		}
		// textName、textValue 保存平台把 skuInfo 或 specInfo 直接返回为文本时拆出的规格。
		textName, textValue := splitOrderSpecText(mtopString(itemInfo[key]))
		if textName != "" || textValue != "" {
			if textName != "" && textValue != "" {
				bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, textName, textValue)
				continue
			}
			if partialName == "" && partialValue == "" {
				partialName, partialValue = textName, textValue
			}
		}
		// nested、ok 保存当前嵌套对象及其类型断言结果。
		nested, ok := itemInfo[key].(map[string]any)
		if !ok {
			continue
		}
		// specName、specValue 保存嵌套对象解析出的规格名称和值。
		specName, specValue = orderSpecFromItemInfo(nested)
		if specName != "" || specValue != "" {
			if specName != "" && specValue != "" {
				bestName, bestValue = preferOrderSpecCandidate(bestName, bestValue, specName, specValue)
				continue
			}
			if partialName == "" && partialValue == "" {
				partialName, partialValue = specName, specValue
			}
		}
	}
	if bestName != "" && bestValue != "" {
		return bestName, bestValue
	}
	return partialName, partialValue
}

// preferOrderSpecCandidate 在多个平台字段同时存在时优先保留维度更多的完整规格结果。
func preferOrderSpecCandidate(currentName, currentValue, candidateName, candidateValue string) (string, string) {
	// current、currentErr 保存当前候选规格及校验错误。
	current, currentErr := orderspec.NormalizeColumns(currentName, currentValue)
	// candidate、candidateErr 保存新候选规格及校验错误。
	candidate, candidateErr := orderspec.NormalizeColumns(candidateName, candidateValue)
	if candidateErr != nil {
		return currentName, currentValue
	}
	if currentErr != nil {
		return candidate.Name, candidate.Value
	}
	if candidate.Dimensions > current.Dimensions {
		return candidate.Name, candidate.Value
	}
	return current.Name, current.Value
}

// orderSpecsFromList 从平台返回的结构化规格数组中提取全部名称和值。
func orderSpecsFromList(raw any) (string, string, bool) {
	// list、ok 保存规格数组及其类型断言结果。
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return "", "", false
	}
	// pairs 保存结构化数组中按平台顺序出现的完整规格对。
	pairs := make([]orderSpecPair, 0, len(list))
	for /* item 表示数组中的一条结构化规格记录。 */ _, item := range list {
		// record、ok 保存当前规格记录及其类型断言结果。
		record, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// name、value 保存当前记录的候选名称和值字段。
		name := firstOrderSpecMTopString(record, []string{"name", "specName", "spec_name", "propName", "propertyName"})
		// value 保存当前记录的候选规格值。
		value := firstOrderSpecMTopString(record, []string{"value", "specValue", "spec_value", "propValue", "propertyValue", "text"})
		if name != "" && value != "" {
			pairs = append(pairs, orderSpecPair{name: name, value: value})
		}
	}
	if len(pairs) == 0 {
		return "", "", false
	}
	// name、value 保存结构化规格数组归一后的名称和值文本。
	name, value := joinOrderSpecPairs(pairs)
	return name, value, true
}

// firstOrderSpecMTopString 按候选键顺序读取第一个非空规格文本字段。
func firstOrderSpecMTopString(record map[string]any, keys []string) string {
	for /* key 表示当前尝试读取的候选字段名。 */ _, key := range keys {
		if value := strings.TrimSpace(mtopString(record[key])); value != "" {
			return value
		}
	}
	return ""
}

// joinOrderSpecPairs 将规格对列表归一成规则配置使用的稳定名称和值文本。
func joinOrderSpecPairs(pairs []orderSpecPair) (string, string) {
	// names、values 保存按相同下标对齐的规格维度名称和值。
	names := make([]string, 0, len(pairs))
	// values 保存与名称列表位置一一对应的规格值。
	values := make([]string, 0, len(pairs))
	for /* pair 表示当前待归一化的规格名称和值。 */ _, pair := range pairs {
		names = append(names, pair.name)
		values = append(values, pair.value)
	}
	return strings.Join(names, "；"), strings.Join(values, "；")
}

// orderSpecPair 保存组合 SKU 中按平台顺序出现的一组规格名称和值。
type orderSpecPair struct {
	// name 是规格维度名称，例如“颜色”。
	name string
	// value 是该规格维度的实际成交值，例如“红色”。
	value string
}

// splitOrderSpecText 将平台返回的组合规格文本归一为完整的规格名称和值列表。
// 多维 SKU 使用中文分号连接各维度，旧版单维 SKU 的结果保持不变。
func splitOrderSpecText(raw string) (string, string) {
	// text 保存去除首尾空白后的组合规格文本。
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", ""
	}
	// pairs 保存按平台文本顺序解析出的全部规格对，避免只保留第一个维度造成规则串配。
	pairs := make([]orderSpecPair, 0, 2)
	for /* segment 表示多规格文本中的一个候选规格片段。 */ _, segment := range splitOrderSpecSegments(text) {
		// specName、specValue 保存当前片段两侧的完整规格名称和值。
		specName, specValue, ok := splitOrderSpecSegment(segment)
		if ok {
			pairs = append(pairs, orderSpecPair{name: specName, value: specValue})
		}
	}
	if len(pairs) > 0 {
		// names、values 使用稳定分隔符保留每一个 SKU 维度，供规则精确匹配。
		return joinOrderSpecPairs(pairs)
	}
	// fields 兼容平台以单个空格连接规格名和值的简化返回格式。
	fields := strings.Fields(text)
	if len(fields) == 2 && !containsOrderSpecListDelimiter(text) {
		return fields[0], fields[1]
	}
	return "", ""
}

// splitOrderSpecSegments 按“后方确实开始新规格对”的列表分隔符切分文本。
// 这样既支持逗号、分号等平台格式，也不会把规格值中的斜杠或普通逗号误当成维度边界。
func splitOrderSpecSegments(text string) []string {
	// segments 保存按完整规格对边界切出的候选片段。
	segments := make([]string, 0, 2)
	// start 保存当前候选片段的字节起点。
	start := 0
	for /* index、char 表示当前列表分隔符的字节位置和字符。 */ index, char := range text {
		if !isOrderSpecListDelimiter(char) {
			continue
		}
		// next 保存分隔符之后的下一个候选片段起点。
		next := index + len(string(char))
		if next >= len(text) || (!hasOrderSpecPairPrefix(text[next:]) &&
			(isOrderSpecCommaDelimiter(char) || !hasOrderSpecPairAnywhere(text[next:]))) {
			continue
		}
		segments = append(segments, text[start:index])
		start = next
	}
	segments = append(segments, text[start:])
	return segments
}

// isOrderSpecCommaDelimiter 标记逗号类分隔符；平台也可能把逗号放在一个规格值内部。
func isOrderSpecCommaDelimiter(char rune) bool {
	return char == '，' || char == ','
}

// isOrderSpecListDelimiter 判断字符是否是平台用于连接多个规格维度的分隔符。
func isOrderSpecListDelimiter(char rune) bool {
	return char == '；' || char == ';' || char == '\n' || char == '\r' || char == '，' || char == ',' || char == '|'
}

// containsOrderSpecListDelimiter 判断文本是否包含组合规格列表分隔符。
func containsOrderSpecListDelimiter(text string) bool {
	return strings.ContainsAny(text, "；;\n\r，,|")
}

// hasOrderSpecPairPrefix 判断文本开头直到下一个列表分隔符是否包含完整规格对。
func hasOrderSpecPairPrefix(text string) bool {
	// end 保存开头候选片段的字节结束位置。
	end := len(text)
	for /* index、char 表示当前扫描位置和列表分隔符。 */ index, char := range text {
		if isOrderSpecListDelimiter(char) {
			end = index
			break
		}
	}
	// ok 标记开头候选片段是否已经形成完整规格对。
	_, _, ok := splitOrderSpecSegment(text[:end])
	return ok
}

// hasOrderSpecPairAnywhere 判断剩余文本中是否存在后续完整规格对，用于跳过分隔符之间的脏片段。
func hasOrderSpecPairAnywhere(text string) bool {
	for /* segment 表示剩余文本中的一个候选规格片段。 */ _, segment := range strings.FieldsFunc(text, isOrderSpecListDelimiter) {
		// ok 标记当前候选片段是否可作为完整规格对。
		if _, _, ok := splitOrderSpecSegment(segment); ok {
			return true
		}
	}
	return false
}

// splitOrderSpecSegment 从单个候选片段中提取第一个名称和值分隔符。
func splitOrderSpecSegment(segment string) (string, string, bool) {
	segment = strings.TrimSpace(segment)
	// separatorIndex、separatorLength 保存第一个名称和值分隔符的位置及字节长度。
	separatorIndex, separatorLength := -1, 0
	for /* separator 表示当前尝试识别的名称和值分隔符。 */ _, separator := range []string{"：", ":", "="} {
		// index 保存当前分隔符在候选片段中的字节位置。
		if index := strings.Index(segment, separator); index >= 0 && (separatorIndex < 0 || index < separatorIndex) {
			separatorIndex, separatorLength = index, len(separator)
		}
	}
	if separatorIndex <= 0 || separatorIndex+separatorLength >= len(segment) {
		return "", "", false
	}
	// name、value 保存分隔符两侧清理空白后的规格名称和值。
	name := strings.TrimSpace(segment[:separatorIndex])
	// value 保存分隔符右侧清理空白后的规格值。
	value := strings.TrimSpace(segment[separatorIndex+separatorLength:])
	return name, value, name != "" && value != ""
}

// buildOrderDetailQuery 封装build订单Detail查询业务协调。
func buildOrderDetailQuery(t, sign string) string {
	return "jsv=2.7.2&appKey=" + protocol.SignAppKey +
		"&t=" + t + "&sign=" + sign +
		"&v=1.0&type=originaljson&accountSite=xianyu&dataType=json&timeout=20000" +
		"&api=mtop.idle.web.trade.order.detail&sessionOption=AutoLoginOnly&valueType=string"
}
