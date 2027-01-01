package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	goofishapp "xianyu-go/internal/application/goofishitems"
	itemapp "xianyu-go/internal/application/items"
	"xianyu-go/internal/auth"
)

// GoofishItemsPort 是货源台专用商品接口的应用端口（goofish fork）。
type GoofishItemsPort = goofishapp.Port

// goofishItemsApplication 返回货源台商品端口；未装配时为 nil。
func (s *Server) goofishItemsApplication() GoofishItemsPort {
	return s.applicationServiceSet().goofishItems
}

// mountVersionedGoofishItems 挂载货源台专用商品接口，鉴权与其他 /api/v1 接口相同。
func (s *Server) mountVersionedGoofishItems(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(s.Auth.Middleware)
		r.Use(auth.RequireAuth)
		r.Get("/api/v1/goofish/items/{cookie_id}/edit-detail", s.goofishEditDetail)
		r.Get("/api/v1/goofish/items/{cookie_id}/on-sale", s.goofishOnSale)
		r.Post("/api/v1/goofish/items/publish", s.goofishPublish)
		r.Post("/api/v1/goofish/items/{cookie_id}/{item_id}/edit", s.goofishEdit)
		r.Post("/api/v1/goofish/items/{cookie_id}/{item_id}/downshelf", s.goofishDownshelf)
		r.Post("/api/v1/goofish/items/{cookie_id}/{item_id}/polish", s.goofishPolish)
	})
}

// goofishPort 返回端口；未装配时写 503。
func (s *Server) goofishPort(w http.ResponseWriter) (GoofishItemsPort, bool) {
	// port 是当前服务装配的货源台商品应用端口。
	port := s.goofishItemsApplication()
	if port == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "goofish_items_unavailable", "货源台商品接口未启用", "")
		return nil, false
	}
	return port, true
}

// goofishOwnedAccount 校验账号归属；失败时已写响应。
func (s *Server) goofishOwnedAccount(w http.ResponseWriter, r *http.Request, cookieID string) (int64, bool) {
	if strings.TrimSpace(cookieID) == "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "缺少 cookie_id", "")
		return 0, false
	}
	// userID 是当前账号归属的登录用户编号，ok 表示归属校验是否通过。
	_, userID, ok := s.cookieForCurrentUser(w, r, cookieID)
	return userID, ok
}

// goofishEditDetail 原样返回 editDetail 的 data（只读）。
func (s *Server) goofishEditDetail(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	// cookieID 是路径参数指定的闲鱼账号标识。
	cookieID := chi.URLParam(r, "cookie_id")
	// itemID 是待查询编辑详情的目标商品编号。
	itemID := strings.TrimSpace(r.URL.Query().Get("item_id"))
	if itemID == "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "缺少 item_id", "")
		return
	}
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	// data 是平台返回的商品编辑详情原始结构，err 是读取或平台失败原因。
	data, err := port.EditDetail(r.Context(), userID, cookieID, itemID)
	if err != nil {
		s.writeGoofishError(w, "edit_detail", err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// goofishOnSale 返回一页在售商品。
func (s *Server) goofishOnSale(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	// cookieID 是路径参数指定的闲鱼账号标识。
	cookieID := chi.URLParam(r, "cookie_id")
	// page 是请求的在售列表页码，默认从第 1 页开始。
	page := 1
	// raw 是查询参数中的原始页码字符串。
	if raw := strings.TrimSpace(r.URL.Query().Get("page")); raw != "" {
		// parsed 是解析出的整数页码，err 是数字解析失败原因。
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "page 必须是 1–500 的整数", "")
			return
		}
		page = parsed
	}
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	// result 保存本页在售商品与分页标记，err 是平台调用失败原因。
	result, err := port.OnSale(r.Context(), userID, cookieID, page)
	if err != nil {
		s.writeGoofishError(w, "on_sale", err)
		return
	}
	// items 保证 JSON 编码为非空数组而非 null。
	items := result.Items
	if items == nil {
		items = []goofishapp.OnSaleItem{}
	}
	writeJSON(w, http.StatusOK, goofishOnSaleResponse{Success: true, Items: items, HasMore: result.HasMore, Page: page})
}

// goofishPublish 按模板商品发布新商品。
func (s *Server) goofishPublish(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	if !parseMultipartRequest(w, r, maxItemPublishBytes, maxOrderImportBytes, "商品发布图片总大小不能超过 96 MiB") {
		return
	}
	// cookieID 是待发布商品所属的闲鱼账号标识。
	cookieID := strings.TrimSpace(r.FormValue("cookie_id"))
	// templateItemID 是复用类目与发布参数的线上模板商品编号。
	templateItemID := strings.TrimSpace(r.FormValue("template_item_id"))
	// templatePayloadRaw 是免模板发布时提交的静态模板 JSON 原文。
	templatePayloadRaw := strings.TrimSpace(r.FormValue("template_payload"))
	// title 是新发布商品的标题。
	title := strings.TrimSpace(r.FormValue("title"))
	// description 是新发布商品的正文描述。
	description := r.FormValue("description")
	if title == "" || (templateItemID == "" && templatePayloadRaw == "") {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "title 必填，且 template_item_id 或 template_payload 至少提供一个", "")
		return
	}
	// templatePayload 保存反序列化后的静态模板对象。
	var templatePayload map[string]any
	if templatePayloadRaw != "" {
		// err 保存静态模板 JSON 反序列化失败原因。
		if err := json.Unmarshal([]byte(templatePayloadRaw), &templatePayload); err != nil || len(templatePayload) == 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "template_payload 必须是非空 JSON 对象", "")
			return
		}
	}
	// priceCents 是按分转换后的商品售价，err 是金额格式校验失败原因。
	priceCents, err := parseMoneyCents(r.FormValue("price"))
	if err != nil || priceCents <= 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "price 必须是大于 0 的金额（元，最多两位小数）", "")
		return
	}
	// images 是本次 multipart 表单读取到的待上传商品图片列表，err 是图片数量或格式错误。
	images, err := readPublishImageField(r, "images", goofishMaxImages, true)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", err.Error(), "")
		return
	}
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	// result 保存发布成功后的新商品 ID、链接及本地同步警告，err 是发布失败原因。
	result, err := port.Publish(r.Context(), goofishapp.PublishInput{
		UserID: userID, CookieID: cookieID, TemplateItemID: templateItemID, TemplatePayload: templatePayload, Title: title,
		Description: description, PriceCents: priceCents, Images: goofishAppImages(images),
	})
	if err != nil {
		s.writeGoofishError(w, "publish", err)
		return
	}
	writeJSON(w, http.StatusOK, goofishWriteResponse{Success: true, ItemID: result.ItemID, ItemURL: result.ItemURL, Warnings: result.Warnings})
}

// goofishEdit 修改已有商品的标题、描述、价格或图片。
func (s *Server) goofishEdit(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	if !parseMultipartRequest(w, r, maxItemPublishBytes, maxOrderImportBytes, "商品图片总大小不能超过 96 MiB") {
		return
	}
	// cookieID 和 itemID 是路径参数指定的账号标识与待编辑商品编号。
	cookieID, itemID := chi.URLParam(r, "cookie_id"), strings.TrimSpace(chi.URLParam(r, "item_id"))
	// input 汇总本次表单中实际提交的局部修改字段。
	input := goofishapp.EditInput{CookieID: cookieID, ItemID: itemID}
	// values 和 present 检查表单是否显式传入 title 字段。
	if values, present := r.MultipartForm.Value["title"]; present && len(values) > 0 {
		// title 是去除首尾空白后的新商品标题。
		title := strings.TrimSpace(values[0])
		if title == "" {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "title 不能为空", "")
			return
		}
		input.Title = &title
	}
	// values 和 present 检查表单是否显式传入 description 字段。
	if values, present := r.MultipartForm.Value["description"]; present && len(values) > 0 {
		// description 是待更新的商品正文描述。
		description := values[0]
		input.Description = &description
	}
	// values 和 present 检查表单是否显式传入 price 字段。
	if values, present := r.MultipartForm.Value["price"]; present && len(values) > 0 {
		// priceCents 是按分转换后的新售价，err 是金额解析失败原因。
		priceCents, err := parseMoneyCents(values[0])
		if err != nil || priceCents <= 0 {
			writeErrCode(w, http.StatusBadRequest, "invalid_request", "price 必须是大于 0 的金额（元，最多两位小数）", "")
			return
		}
		input.PriceCents = &priceCents
	}
	// images 是本次可选上传的替换商品图片列表，err 是图片校验失败原因。
	images, err := readPublishImageField(r, "images", goofishMaxImages, false)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", err.Error(), "")
		return
	}
	input.Images = goofishAppImages(images)
	if input.Title == nil && input.Description == nil && input.PriceCents == nil && len(input.Images) == 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "至少给出 title、description、price、images 之一", "")
		return
	}
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	input.UserID = userID
	// result 保存编辑完成后的商品编号与同步警告，err 是编辑失败原因。
	result, err := port.Edit(r.Context(), input)
	if err != nil {
		s.writeGoofishError(w, "edit", err)
		return
	}
	writeJSON(w, http.StatusOK, goofishWriteResponse{Success: true, ItemID: result.ItemID, Warnings: result.Warnings})
}

// goofishDownshelf 下架商品。
func (s *Server) goofishDownshelf(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	// cookieID 和 itemID 是路径参数指定的账号标识与待下架商品编号。
	cookieID, itemID := chi.URLParam(r, "cookie_id"), strings.TrimSpace(chi.URLParam(r, "item_id"))
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	// result 保存下架完成后的商品编号与同步警告，err 是下架失败原因。
	result, err := port.Downshelf(r.Context(), userID, cookieID, itemID)
	if err != nil {
		s.writeGoofishError(w, "downshelf", err)
		return
	}
	writeJSON(w, http.StatusOK, goofishWriteResponse{Success: true, ItemID: result.ItemID, Status: "off_shelf", Warnings: result.Warnings})
}

// goofishPolish 擦亮商品；今天已经擦亮过也算成功（status=already_polished）。
func (s *Server) goofishPolish(w http.ResponseWriter, r *http.Request) {
	// port 是货源台商品应用端口，ok 标记端口是否可用。
	port, ok := s.goofishPort(w)
	if !ok {
		return
	}
	// cookieID 和 itemID 是路径参数指定的账号标识与待擦亮商品编号。
	cookieID, itemID := chi.URLParam(r, "cookie_id"), strings.TrimSpace(chi.URLParam(r, "item_id"))
	// userID 是已通过归属校验的当前用户标识，ok 标记校验结果。
	userID, ok := s.goofishOwnedAccount(w, r, cookieID)
	if !ok {
		return
	}
	// result 保存擦亮结果及当日是否已擦亮标记，err 是擦亮失败原因。
	result, err := port.Polish(r.Context(), userID, cookieID, itemID)
	if err != nil {
		s.writeGoofishError(w, "polish", err)
		return
	}
	// status 区分本次新擦亮与当日已擦亮的幂等收口状态。
	status := "polished"
	if result.AlreadyPolished {
		status = "already_polished"
	}
	writeJSON(w, http.StatusOK, goofishWriteResponse{Success: true, ItemID: result.ItemID, Status: status, Warnings: result.Warnings})
}

// goofishWriteResponse 是发布/编辑/下架/擦亮的成功响应；本地同步问题放在 warnings，不影响成功语义。
type goofishWriteResponse struct {
	// Success 恒为 true。
	Success bool `json:"success"`
	// ItemID 是闲鱼商品 ID。
	ItemID string `json:"item_id"`
	// ItemURL 是商品网页地址（发布时返回）。
	ItemURL string `json:"item_url,omitempty"`
	// Status 是下架后的 off_shelf，或擦亮后的 polished / already_polished。
	Status string `json:"status,omitempty"`
	// Warnings 是闲鱼已成功但本地同步失败的说明。
	Warnings []string `json:"warnings,omitempty"`
}

// goofishOnSaleResponse 是在售列表一页的响应。
type goofishOnSaleResponse struct {
	// Success 恒为 true。
	Success bool `json:"success"`
	// Items 是本页商品。
	Items []goofishapp.OnSaleItem `json:"items"`
	// HasMore 表示还有下一页。
	HasMore bool `json:"has_more"`
	// Page 是本页页码。
	Page int `json:"page"`
}

// writeGoofishError 按货源台错误约定写响应：
// 4xx 肯定没改到闲鱼；409 risk_control 风控；502 *_failed 明确拒绝；502 *_uncertain 结果不明。
func (s *Server) writeGoofishError(w http.ResponseWriter, op string, err error) {
	// appErr 保存解包后的货源台结构化业务错误，未命中时兜底归类为明确拒绝。
	var appErr *goofishapp.Error
	if !errors.As(err, &appErr) {
		appErr = &goofishapp.Error{Op: op, Kind: goofishapp.KindRejected, Message: err.Error()}
	}
	// status 和 code 是按货源台错误分类映射得到的 HTTP 状态码与业务错误码。
	status, code := goofishStatus(op, appErr.Kind)
	// message 是输出给调用方的错误说明，空白时回落为错误码本身。
	message := strings.TrimSpace(appErr.Message)
	if message == "" {
		message = code
	}
	if s.Logger != nil && status >= http.StatusInternalServerError {
		s.Logger.Error("货源台商品接口失败", "op", op, "code", code, "err", message)
	}
	writeErrCode(w, status, code, message, "")
}

// goofishStatus 把失败分类映射为 HTTP 状态和 code。
func goofishStatus(op string, kind goofishapp.ErrorKind) (int, string) {
	switch kind {
	case goofishapp.KindInvalid:
		return http.StatusBadRequest, "invalid_request"
	case goofishapp.KindNotFound:
		return http.StatusNotFound, "item_not_found"
	case goofishapp.KindAlreadyOffShelf:
		return http.StatusConflict, "already_off_shelf"
	case goofishapp.KindAccountOffline:
		return http.StatusConflict, "account_offline"
	case goofishapp.KindRisk:
		return http.StatusConflict, "risk_control"
	case goofishapp.KindUpstreamUnreachable:
		return http.StatusServiceUnavailable, "upstream_unreachable"
	case goofishapp.KindUncertain:
		return http.StatusBadGateway, op + "_uncertain"
	default:
		return http.StatusBadGateway, op + "_failed"
	}
}

// goofishAppImages 转换上传图片。
func goofishAppImages(images []itemapp.Image) []goofishapp.Image {
	// out 保存转换后的货源台图片载荷切片。
	out := make([]goofishapp.Image, 0, len(images))
	// img 是当前待转换的上传图片条目。
	for _, img := range images {
		out = append(out, goofishapp.Image{Filename: img.Filename, ContentType: img.ContentType, Data: img.Data})
	}
	return out
}

// goofishMaxImages 是单个商品最多的图片数。
const goofishMaxImages = 9
