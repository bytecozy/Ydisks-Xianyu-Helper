package server

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"testing"

	goofishapp "xianyu-go/internal/application/goofishitems"
)

// goofishStubPort 是货源台商品端口替身。
type goofishStubPort struct {
	err         error
	lastPublish goofishapp.PublishInput
	lastEdit    goofishapp.EditInput
	already     bool
	calls       int
}

// EditDetail 返回测试用的静态商品编辑详情。
func (p *goofishStubPort) EditDetail(_ context.Context, _ int64, _, itemID string) (map[string]any, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	return map[string]any{"itemId": itemID, "itemCatDTO": map[string]any{"catId": "1"}}, nil
}

// Publish 记录发布输入并返回固定的模拟商品 ID 与链接。
func (p *goofishStubPort) Publish(_ context.Context, input goofishapp.PublishInput) (goofishapp.WriteResult, error) {
	p.calls++
	p.lastPublish = input
	if p.err != nil {
		return goofishapp.WriteResult{}, p.err
	}
	return goofishapp.WriteResult{ItemID: "777", ItemURL: "https://www.goofish.com/item?id=777"}, nil
}

// Edit 记录编辑输入并返回携带本地同步警告的写结果。
func (p *goofishStubPort) Edit(_ context.Context, input goofishapp.EditInput) (goofishapp.WriteResult, error) {
	p.calls++
	p.lastEdit = input
	if p.err != nil {
		return goofishapp.WriteResult{}, p.err
	}
	return goofishapp.WriteResult{ItemID: input.ItemID, Warnings: []string{"本地同步失败"}}, nil
}

// Downshelf 返回模拟下架成功结果。
func (p *goofishStubPort) Downshelf(_ context.Context, _ int64, _, itemID string) (goofishapp.WriteResult, error) {
	p.calls++
	if p.err != nil {
		return goofishapp.WriteResult{}, p.err
	}
	return goofishapp.WriteResult{ItemID: itemID}, nil
}

// Polish 按桩状态返回新擦亮或当日已擦亮结果。
func (p *goofishStubPort) Polish(_ context.Context, _ int64, _, itemID string) (goofishapp.PolishResult, error) {
	p.calls++
	if p.err != nil {
		return goofishapp.PolishResult{}, p.err
	}
	return goofishapp.PolishResult{ItemID: itemID, AlreadyPolished: p.already}, nil
}

// OnSale 返回包含单件模拟在售商品的分页结果。
func (p *goofishStubPort) OnSale(context.Context, int64, string, int) (goofishapp.OnSalePage, error) {
	p.calls++
	if p.err != nil {
		return goofishapp.OnSalePage{}, p.err
	}
	return goofishapp.OnSalePage{Items: []goofishapp.OnSaleItem{{ItemID: "1", Title: "a", Price: "9.9", Status: "on_sale"}}, HasMore: true}, nil
}

// goofishMultipart 构造 multipart 请求体。
func goofishMultipart(t *testing.T, fields map[string]string, images int) (*bytes.Buffer, string) {
	t.Helper()
	// body 缓存序列化后的 multipart 表单字节流。
	var body bytes.Buffer
	// writer 按边界编码表单文本字段和 PNG 图片分片。
	writer := multipart.NewWriter(&body)
	// k 和 v 遍历需要写入表单的键值对。
	for k, v := range fields {
		_ = writer.WriteField(k, v)
	}
	// i 控制生成的伪造 PNG 图片分片序号。
	for i := 0; i < images; i++ {
		// header 声明图片分片的表单字段名与 MIME 类型。
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", `form-data; name="images"; filename="a.png"`)
		header.Set("Content-Type", "image/png")
		// part 是新建的图片分片写入器，err 是创建分片失败原因。
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("\x89PNG\r\n\x1a\nfake"))
	}
	_ = writer.Close()
	return &body, writer.FormDataContentType()
}

// TestGoofishItemRoutesSuccessContracts 覆盖六个货源台接口的成功响应契约。
func TestGoofishItemRoutesSuccessContracts(t *testing.T) {
	// server、cleanup 构造带隔离数据库的测试 HTTP 服务。
	server, _, cleanup := newTestServer(t)
	defer cleanup()
	// port 注入记录调用入参的货源台商品桩端口。
	port := &goofishStubPort{}
	server.applications.goofishItems = port
	// handler 是挂载完整路由的 HTTP 处理器。
	handler := server.Router()
	// session 是登录后的管理员会话 Cookie。
	session := loginHelper(t, handler)

	// do 附加管理员会话执行请求并校验 OpenAPI 成功响应契约。
	do := func(request *http.Request) *httptest.ResponseRecorder {
		request.AddCookie(session)
		// recorder 捕获当前请求的实际 HTTP 响应。
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		assertOpenAPISuccessResponse(t, request, recorder)
		return recorder
	}

	// body 和 contentType 是按模板商品发布接口的 multipart 表单数据与头值。
	body, contentType := goofishMultipart(t, map[string]string{"cookie_id": "acc1", "template_item_id": "100", "title": "标题", "description": "正文", "price": "88.5"}, 2)
	// request 是模板商品发布请求。
	request := httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/publish", body)
	request.Header.Set("Content-Type", contentType)
	// recorder 保存模板发布响应结果。
	recorder := do(request)
	// published 解码发布响应体以校验新商品 ID 与链接。
	var published map[string]any
	_ = json.Unmarshal(recorder.Body.Bytes(), &published)
	if published["item_id"] != "777" || published["item_url"] != "https://www.goofish.com/item?id=777" {
		t.Fatalf("publish body = %s", recorder.Body.String())
	}
	if port.lastPublish.PriceCents != 8850 || len(port.lastPublish.Images) != 2 || port.lastPublish.TemplateItemID != "100" || port.lastPublish.UserID == 0 {
		t.Fatalf("publish input = %+v", port.lastPublish)
	}

	body, contentType = goofishMultipart(t, map[string]string{
		"cookie_id":        "acc1",
		"template_payload": `{"itemCatDTO":{"catId":"50023914","channelCatId":"202032502"}}`,
		"title":            "静态模板标题",
		"description":      "正文",
		"price":            "120",
	}, 1)
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/publish", body)
	request.Header.Set("Content-Type", contentType)
	recorder = do(request)
	if port.lastPublish.TemplateItemID != "" || port.lastPublish.TemplatePayload == nil || port.lastPublish.PriceCents != 12000 {
		t.Fatalf("static publish input = %+v body=%s", port.lastPublish, recorder.Body.String())
	}

	body, contentType = goofishMultipart(t, map[string]string{"price": "10"}, 0)
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/555/edit", body)
	request.Header.Set("Content-Type", contentType)
	recorder = do(request)
	if port.lastEdit.ItemID != "555" || port.lastEdit.PriceCents == nil || *port.lastEdit.PriceCents != 1000 || port.lastEdit.Title != nil || port.lastEdit.Description != nil {
		t.Fatalf("edit input = %+v", port.lastEdit)
	}
	if !bytes.Contains(recorder.Body.Bytes(), []byte("warnings")) {
		t.Fatalf("edit body = %s", recorder.Body.String())
	}

	recorder = do(httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/555/downshelf", nil))
	if !bytes.Contains(recorder.Body.Bytes(), []byte(`"status":"off_shelf"`)) {
		t.Fatalf("downshelf body = %s", recorder.Body.String())
	}
	recorder = do(httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/555/polish", nil))
	if !bytes.Contains(recorder.Body.Bytes(), []byte(`"status":"polished"`)) || !bytes.Contains(recorder.Body.Bytes(), []byte(`"item_id":"555"`)) {
		t.Fatalf("polish body = %s", recorder.Body.String())
	}
	port.already = true
	recorder = do(httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/555/polish", nil))
	if !bytes.Contains(recorder.Body.Bytes(), []byte(`"status":"already_polished"`)) {
		t.Fatalf("polish again body = %s", recorder.Body.String())
	}
	recorder = do(httptest.NewRequest(http.MethodGet, "/api/v1/goofish/items/acc1/on-sale?page=2", nil))
	if !bytes.Contains(recorder.Body.Bytes(), []byte(`"has_more":true`)) {
		t.Fatalf("on-sale body = %s", recorder.Body.String())
	}
	recorder = do(httptest.NewRequest(http.MethodGet, "/api/v1/goofish/items/acc1/edit-detail?item_id=555", nil))
	if !bytes.Contains(recorder.Body.Bytes(), []byte(`"itemId":"555"`)) {
		t.Fatalf("edit-detail body = %s", recorder.Body.String())
	}
}

// TestGoofishItemRoutesErrorConvention 验证错误约定：4xx 没做成、409 风控、502 *_failed / *_uncertain。
func TestGoofishItemRoutesErrorConvention(t *testing.T) {
	// server、cleanup 构造带隔离数据库的测试 HTTP 服务。
	server, _, cleanup := newTestServer(t)
	defer cleanup()
	// handler 是测试服务的完整 HTTP 路由器。
	handler := server.Router()
	// session 是登录后的管理员会话 Cookie。
	session := loginHelper(t, handler)
	// cases 穷举货源台商品错误类型对应的 HTTP 状态码与业务错误码。
	cases := []struct {
		name       string
		kind       goofishapp.ErrorKind
		path       string
		wantStatus int
		wantCode   string
	}{
		{"downshelf rejected", goofishapp.KindRejected, "/api/v1/goofish/items/acc1/9/downshelf", 502, "downshelf_failed"},
		{"downshelf upstream unreachable", goofishapp.KindUpstreamUnreachable, "/api/v1/goofish/items/acc1/9/downshelf", 503, "upstream_unreachable"},
		{"downshelf uncertain", goofishapp.KindUncertain, "/api/v1/goofish/items/acc1/9/downshelf", 502, "downshelf_uncertain"},
		{"downshelf already off", goofishapp.KindAlreadyOffShelf, "/api/v1/goofish/items/acc1/9/downshelf", 409, "already_off_shelf"},
		{"downshelf missing", goofishapp.KindNotFound, "/api/v1/goofish/items/acc1/9/downshelf", 404, "item_not_found"},
		{"risk", goofishapp.KindRisk, "/api/v1/goofish/items/acc1/9/downshelf", 409, "risk_control"},
		{"offline", goofishapp.KindAccountOffline, "/api/v1/goofish/items/acc1/9/downshelf", 409, "account_offline"},
		{"invalid", goofishapp.KindInvalid, "/api/v1/goofish/items/acc1/9/downshelf", 400, "invalid_request"},
		{"polish rejected", goofishapp.KindRejected, "/api/v1/goofish/items/acc1/9/polish", 502, "polish_failed"},
		{"polish uncertain", goofishapp.KindUncertain, "/api/v1/goofish/items/acc1/9/polish", 502, "polish_uncertain"},
		{"polish missing", goofishapp.KindNotFound, "/api/v1/goofish/items/acc1/9/polish", 404, "item_not_found"},
		{"polish risk", goofishapp.KindRisk, "/api/v1/goofish/items/acc1/9/polish", 409, "risk_control"},
		{"polish offline", goofishapp.KindAccountOffline, "/api/v1/goofish/items/acc1/9/polish", 409, "account_offline"},
		{"on-sale failed", goofishapp.KindRejected, "/api/v1/goofish/items/acc1/on-sale", 502, "on_sale_failed"},
	}
	// tc 遍历每条错误约定用例并校验 OpenAPI 响应格式。
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server.applications.goofishItems = &goofishStubPort{err: &goofishapp.Error{Kind: tc.kind, Message: "闲鱼原文"}}
			// method 按接口路径选择 POST 或 GET 请求方法。
			method := http.MethodPost
			if tc.path == "/api/v1/goofish/items/acc1/on-sale" {
				method = http.MethodGet
			}
			// request 是当前子用例发出的 HTTP 请求。
			request := httptest.NewRequest(method, tc.path, nil)
			request.AddCookie(session)
			// recorder 捕获当前子用例响应。
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			// payload 解码统一错误信封中的错误码与错误消息。
			var payload struct{ Code, Message string }
			_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
			if recorder.Code != tc.wantStatus || payload.Code != tc.wantCode || payload.Message != "闲鱼原文" {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			assertOpenAPIResponse(t, request, recorder)
		})
	}

	// 参数错误、账号不属于当前用户、接口未装配都不应调用端口。
	// port 统计在非法请求下是否被误调用。
	port := &goofishStubPort{}
	server.applications.goofishItems = port
	// body 和 contentType 构造价格为 0 的非法发布表单。
	body, contentType := goofishMultipart(t, map[string]string{"cookie_id": "acc1", "template_item_id": "1", "title": "t", "price": "0"}, 1)
	// request 是非法参数校验请求。
	request := httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/publish", body)
	request.Header.Set("Content-Type", contentType)
	request.AddCookie(session)
	// recorder 捕获非法参数时的 400 响应。
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("price=0 status=%d", recorder.Code)
	}
	// fields 遍历缺少模板或静态模板 JSON 非法的表单组合。
	for _, fields := range []map[string]string{
		{"cookie_id": "acc1", "title": "t", "price": "10"},
		{"cookie_id": "acc1", "template_payload": "not-json", "title": "t", "price": "10"},
		{"cookie_id": "acc1", "template_payload": "{}", "title": "t", "price": "10"},
	} {
		body, contentType = goofishMultipart(t, fields, 1)
		request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/publish", body)
		request.Header.Set("Content-Type", contentType)
		request.AddCookie(session)
		recorder = httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid template fields %v status=%d body=%s", fields, recorder.Code, recorder.Body.String())
		}
	}
	body, contentType = goofishMultipart(t, map[string]string{}, 0)
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/9/edit", body)
	request.Header.Set("Content-Type", contentType)
	request.AddCookie(session)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("empty edit status=%d", recorder.Code)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/not-mine/9/downshelf", nil)
	request.AddCookie(session)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("not owned status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/not-mine/9/polish", nil)
	request.AddCookie(session)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("polish not owned status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if port.calls != 0 {
		t.Fatalf("端口被调用 %d 次", port.calls)
	}
	request = httptest.NewRequest(http.MethodPost, "/api/v1/goofish/items/acc1/9/downshelf", nil)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 status=%d", recorder.Code)
	}
}
