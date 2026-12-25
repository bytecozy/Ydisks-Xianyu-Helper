package mtop

// goofish fork：货源台接口的 publish/edit 载荷构造与文案、字段标准化工具。

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// buildGoofishPublishPayload 按上游已验证的 PC 发布页格式组装 data，类目/属性/发货等取自模板 editDetail。
func buildGoofishPublishPayload(template map[string]any, req GoofishPublishRequest, images []uploadedImage) map[string]any {
	// imagePayloads 按顺序保存发布接口要求的图片对象列表，首张标为主图。
	imagePayloads := make([]any, 0, len(images))
	// i 是图片序号，img 是已上传成功的图片元数据。
	for i, img := range images {
		imagePayloads = append(imagePayloads, publishImagePayload(img, i == 0))
	}
	// cat 提取模板中的商品类目结构。
	cat := mapFromAny(template["itemCatDTO"])
	// text 复制模板文案对象并覆写本次发布标题与描述。
	text := goofishCopyMap(mapFromAny(template["itemTextDTO"]))
	// separate 标记该类目是否启用标题与正文分离模式。
	separate := goofishBool(text["titleDescSeparate"])
	text["titleDescSeparate"] = separate
	text["title"] = strings.TrimSpace(req.Title)
	text["desc"] = goofishDescFor(separate, req.Title, req.Description)
	// labels 复用模板中的属性标签扩展列表，缺失时回落为空数组。
	labels, _ := template["itemLabelExtList"].([]any)
	if labels == nil {
		labels = []any{}
	}
	// protocols 标准化模板中的权益服务协议列表，缺失时填默认关闭项。
	protocols := goofishNormalizeProtocols(template["userRightsProtocols"])
	if len(protocols) == 0 {
		protocols = []any{map[string]any{"enable": false, "serviceCode": "SKILL_PLAY_NO_MIND"}}
	}
	// data 是最终提交给闲鱼 PC 发布接口的完整请求体。
	data := map[string]any{
		"freebies":            goofishBool(template["freebies"]),
		"itemTypeStr":         firstNonEmpty(mtopString(template["itemTypeStr"]), "b"),
		"quantity":            firstNonEmpty(mtopString(template["quantity"]), "1"),
		"simpleItem":          firstNonEmpty(mtopString(template["simpleItem"]), "true"),
		"imageInfoDOList":     imagePayloads,
		"itemTextDTO":         text,
		"itemLabelExtList":    labels,
		"itemPriceDTO":        map[string]any{"priceInCent": strconv.FormatInt(req.PriceCents, 10)},
		"userRightsProtocols": protocols,
		"itemPostFeeDTO":      goofishNormalizePostFee(template["itemPostFeeDTO"]),
		"defaultPrice":        false,
		"itemCatDTO": map[string]any{
			"catId": mtopString(cat["catId"]), "catName": mtopString(cat["catName"]),
			"channelCatId": mtopString(cat["channelCatId"]), "tbCatId": mtopString(cat["tbCatId"]),
		},
		"uniqueCode":   strconv.FormatInt(time.Now().UnixMicro(), 10),
		"sourceId":     goofishSourceID,
		"bizcode":      goofishSourceID,
		"publishScene": goofishSourceID,
	}
	// addr 提取模板发货地址对象，非空时随新商品一并透传。
	if addr := mapFromAny(template["itemAddrDTO"]); len(addr) > 0 {
		data["itemAddrDTO"] = goofishCopyMap(addr)
	}
	return data
}

// goofishEditScalarKeys、goofishEditObjectKeys、goofishEditListKeys 是编辑页从 editDetail 带回 edit 的字段；
// 字段表参考 DoLovya/pyxianyu（MIT）对 PC 编辑页 p_publish-index.js 的抓包整理。
var (
	goofishEditScalarKeys = []string{"attribute_biz_line", "bizcode", "bucketId", "canBargain", "defaultPrice", "freebies", "itemTypeStr", "quantity", "scene", "simpleItem", "supportBargainPrice", "topics"}
	goofishEditObjectKeys = []string{"asyncSecurityInfo", "baseParams", "itemAddrDTO", "itemCatDTO", "itemGroupDTO", "itemPostFeeDTO", "itemPriceDTO", "itemTextDTO", "itemTopicParams", "yhbItemInfoDTO"}
	goofishEditListKeys   = []string{"imageInfoDOList", "itemLabelExtList", "itemProperties", "itemSkuList", "userRightsProtocols"}
)

// buildGoofishEditPayload 从 editDetail 构造 edit data，只替换请求给出的字段。
func buildGoofishEditPayload(detail map[string]any, req GoofishEditRequest, images []uploadedImage) (map[string]any, error) {
	// data 汇总白名单复制并应用局部修改后的编辑请求体。
	data := map[string]any{}
	// group 依次遍历标量、对象和列表三组允许透传的字段白名单。
	for _, group := range [][]string{goofishEditScalarKeys, goofishEditObjectKeys, goofishEditListKeys} {
		// key 是当前检查的白名单字段名。
		for _, key := range group {
			// value 和 ok 提取原始详情中存在的非空字段值做深复制。
			if value, ok := detail[key]; ok && value != nil {
				data[key] = goofishDeepCopy(value)
			}
		}
	}
	data["itemId"] = req.ItemID
	data["uniqueCode"] = strconv.FormatInt(time.Now().UnixMicro(), 10)
	data["sourceId"] = firstNonEmpty(mtopString(detail["sourceId"]), goofishSourceID)
	data["bizcode"] = firstNonEmpty(mtopString(detail["bizcode"]), goofishSourceID)
	data["publishScene"] = firstNonEmpty(mtopString(detail["publishScene"]), goofishSourceID)
	// ok 标记编辑载荷中是否包含运费配置以执行布尔标准化。
	if _, ok := data["itemPostFeeDTO"]; ok {
		data["itemPostFeeDTO"] = goofishNormalizePostFee(data["itemPostFeeDTO"])
	}
	// ok 标记编辑载荷中是否包含服务协议列表以执行布尔标准化。
	if _, ok := data["userRightsProtocols"]; ok {
		data["userRightsProtocols"] = goofishNormalizeProtocols(data["userRightsProtocols"])
	}

	// text 复制商品文案对象以便按需替换标题或正文。
	text := goofishCopyMap(mapFromAny(data["itemTextDTO"]))
	// separate 标记该商品是否启用标题与正文分离存储。
	separate := goofishBool(text["titleDescSeparate"])
	// oldTitle 和 oldBody 保存修改前的原始标题与正文描述。
	oldTitle, oldBody := mtopString(text["title"]), mtopString(text["desc"])
	if !separate {
		oldTitle, oldBody = goofishSplitText(oldTitle, oldBody)
	}
	if req.Title != nil || req.Description != nil {
		// title 和 body 保存合并请求补丁后的目标标题与正文。
		title, body := oldTitle, oldBody
		if req.Title != nil {
			title = strings.TrimSpace(*req.Title)
		}
		if req.Description != nil {
			body = *req.Description
		}
		if strings.TrimSpace(title) == "" {
			return nil, goofishInvalid("edit", "商品当前没有标题，修改描述时必须同时给 title")
		}
		// err 校验编辑后的标题不为空且不含换行符。
		if err := validateGoofishTitle("edit", title); err != nil {
			return nil, err
		}
		text["title"] = title
		text["desc"] = goofishDescFor(separate, title, body)
		// ok 仅在原商品存在 titleDescSeparate 字段时写回标准化布尔值。
		if _, ok := text["titleDescSeparate"]; ok {
			text["titleDescSeparate"] = separate
		}
	}
	if len(text) > 0 {
		data["itemTextDTO"] = text
	}

	if req.PriceCents != nil {
		// price 复制价格对象并写入新的售价（分）。
		price := goofishCopyMap(mapFromAny(data["itemPriceDTO"]))
		price["priceInCent"] = strconv.FormatInt(*req.PriceCents, 10)
		// orig 和 err 解析原价字段；原价不高于新售价时去掉原价，避免「原价低于售价」被闲鱼拒绝。
		if orig, err := strconv.ParseInt(mtopString(price["origPriceInCent"]), 10, 64); err == nil && orig > 0 && orig <= *req.PriceCents {
			delete(price, "origPriceInCent")
		}
		data["itemPriceDTO"] = price
	}
	if len(images) > 0 {
		// list 保存替换后的完整商品图片载荷列表。
		list := make([]any, 0, len(images))
		// i 是图片序号，img 是新上传的图片元数据。
		for i, img := range images {
			list = append(list, publishImagePayload(img, i == 0))
		}
		data["imageInfoDOList"] = list
	}
	return data, nil
}

// goofishTemplateUsable 检查模板是否能直接复用。
func goofishTemplateUsable(template map[string]any) error {
	// cat 提取模板类目对象用于校验必填类目 ID。
	cat := mapFromAny(template["itemCatDTO"])
	if strings.TrimSpace(mtopString(cat["catId"])) == "" || strings.TrimSpace(mtopString(cat["channelCatId"])) == "" {
		return goofishInvalid("publish", "模板商品的 editDetail 缺少类目（itemCatDTO.catId/channelCatId），不能当模板")
	}
	if goofishHasSKUs(template) {
		return goofishInvalid("publish", "模板商品是多规格商品，不能当单价模板")
	}
	return nil
}

// goofishHasSKUs 判断 editDetail 是否带多规格 SKU。
func goofishHasSKUs(detail map[string]any) bool {
	// skus 读取商品详情中的 SKU 规格数组。
	skus, _ := detail["itemSkuList"].([]any)
	return len(skus) > 0
}

// validateGoofishTitle 校验标题：不能为空、不能换行（闲鱼卡片标题取描述第一行）。
func validateGoofishTitle(stage, title string) error {
	if strings.TrimSpace(title) == "" {
		return goofishInvalid(stage, "标题不能为空")
	}
	if strings.ContainsAny(strings.TrimSpace(title), "\r\n") {
		return goofishInvalid(stage, "标题不能换行")
	}
	return nil
}

// goofishComposeText 按网页版约定拼描述：标题在第一行，空一行接正文；正文第一行已是标题时原样使用。
func goofishComposeText(title, body string) string {
	title = strings.TrimSpace(title)
	body = strings.Trim(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	if strings.TrimSpace(body) == "" {
		return title
	}
	// firstLine 提取正文首行以判断是否已携带标题。
	firstLine, _, _ := strings.Cut(body, "\n")
	if strings.TrimSpace(firstLine) == title {
		return body
	}
	return title + "\n\n" + body
}

// goofishDescFor 返回 itemTextDTO.desc：标题与描述分开（titleDescSeparate=true）时只放正文，
// 否则按网页版约定把标题放在描述第一行。
func goofishDescFor(separate bool, title, body string) string {
	if separate {
		return strings.Trim(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	}
	return goofishComposeText(title, body)
}

// goofishSplitText 把现有描述拆成标题和正文：第一行等于标题时去掉第一行及其后的空行。
func goofishSplitText(title, desc string) (string, string) {
	desc = strings.ReplaceAll(desc, "\r\n", "\n")
	// firstLine 是描述第一行，rest 是后续正文，hasRest 标记是否存在换行后的正文。
	firstLine, rest, hasRest := strings.Cut(desc, "\n")
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSpace(firstLine)
	}
	if strings.TrimSpace(firstLine) == strings.TrimSpace(title) {
		if !hasRest {
			return title, ""
		}
		return title, strings.TrimLeft(rest, "\n")
	}
	return title, desc
}

// goofishNormalizePostFee 复制发货信息并把布尔字段标准化（editDetail 里常为 "true"/"false" 字符串）。
func goofishNormalizePostFee(value any) map[string]any {
	// out 保存浅复制后的发货配置映射。
	out := goofishCopyMap(mapFromAny(value))
	// key 遍历需要统一转为布尔类型的发货配置字段名。
	for _, key := range []string{"canFreeShipping", "supportFreight", "onlyTakeSelf"} {
		// v 和 ok 提取已存在的原始配置值并转换为布尔类型。
		if v, ok := out[key]; ok {
			out[key] = goofishBool(v)
		}
	}
	return out
}

// goofishNormalizeProtocols 复制服务协议列表并标准化 enable。
func goofishNormalizeProtocols(value any) []any {
	// list 是待标准化的原始协议切片。
	list, _ := value.([]any)
	// out 保存标准化后的协议对象切片。
	out := make([]any, 0, len(list))
	// raw 遍历原始协议条目，跳过非对象项。
	for _, raw := range list {
		// item 是转换后的单条协议映射。
		item := mapFromAny(raw)
		if item == nil {
			continue
		}
		// copied 是当前协议项的浅复制副本。
		copied := goofishCopyMap(item)
		// v 和 ok 提取并标准化协议启用开关。
		if v, ok := copied["enable"]; ok {
			copied["enable"] = goofishBool(v)
		}
		out = append(out, copied)
	}
	return out
}

// goofishBool 把 bool、"true"/"1" 等转成 bool。
func goofishBool(value any) bool {
	// v 按运行时具体类型解析平台宽松布尔表示。
	switch v := value.(type) {
	case bool:
		return v
	case string:
		// s 是去除空白并转小写后的字符串布尔文本。
		s := strings.TrimSpace(strings.ToLower(v))
		return s == "true" || s == "1"
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return false
}

// goofishQuantity 解析数量。
func goofishQuantity(value any) int {
	// n 和 err 将数量字段解析为正整数，无效或非正值回落为 1。
	n, err := strconv.Atoi(strings.TrimSpace(mtopString(value)))
	if err != nil || n <= 0 {
		return 1
	}
	return n
}

// goofishCopyMap 浅复制 map；nil 返回空 map。
func goofishCopyMap(in map[string]any) map[string]any {
	// out 保存新分配的浅拷贝映射。
	out := make(map[string]any, len(in))
	// k 和 v 复制原映射的全部键值对。
	for k, v := range in {
		out[k] = v
	}
	return out
}

// goofishDeepCopy 通过 JSON 往返深复制 editDetail 字段，避免修改调用方的 map。
func goofishDeepCopy(value any) any {
	// raw 和 err 将任意 JSON 兼容值编码为字节流以断开共享引用。
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	// out 保存反序列化还原后的独立深拷贝对象。
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return value
	}
	return out
}
