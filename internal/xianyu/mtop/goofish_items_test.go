package mtop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// goofishTestCookies 是带签名令牌和 unb 的扁平 Cookie。
const goofishTestCookies = "_m_h5_tk=abc_123; _m_h5_tk_enc=enc; unb=2200000001; cookie2=c2"

// goofishCall 记录一次被替身接住的请求。
type goofishRecorded struct {
	api  string
	data map[string]any
}

// goofishStub 是按 API 名称分发的 RoundTripper 替身。
type goofishStub struct {
	mu       sync.Mutex
	calls    []goofishRecorded
	uploads  int
	handlers map[string]func(n int, data map[string]any, req *http.Request) (*http.Response, error)
	counts   map[string]int
}

// newGoofishStub 创建初始化好分发映射的货源台 MTOP 传输替身。
func newGoofishStub() *goofishStub {
	return &goofishStub{handlers: map[string]func(int, map[string]any, *http.Request) (*http.Response, error){}, counts: map[string]int{}}
}

// RoundTrip 拦截图片上传与 MTOP API 请求，记录调用并按 API 名分发给测试桩处理器。
func (s *goofishStub) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Host, "stream-upload") {
		s.mu.Lock()
		s.uploads++
		// n 是当前累计的图片上传序号。
		n := s.uploads
		s.mu.Unlock()
		// h 是测试注入的自定义图片上传响应处理器。
		if h := s.handlers["upload"]; h != nil {
			return h(n, nil, req)
		}
		return goofishJSON(req, 200, `{"success":true,"object":{"url":"https://img.alicdn.com/up`+string(rune('0'+n))+`.jpg","pix":"800x600"}}`), nil
	}
	// api 提取当前请求调用的 MTOP 接口名称。
	api := req.URL.Query().Get("api")
	// body 读取原始表单请求体字节。
	body, _ := io.ReadAll(req.Body)
	// form 解析出 data 表单字段。
	form, _ := url.ParseQuery(string(body))
	// data 解码本次提交的 JSON 业务载荷供断言核对。
	var data map[string]any
	_ = json.Unmarshal([]byte(form.Get("data")), &data)
	s.mu.Lock()
	s.calls = append(s.calls, goofishRecorded{api: api, data: data})
	s.counts[api]++
	// n 是当前接口被调用的累计序号。
	n := s.counts[api]
	// h 是当前接口绑定的自定义测试响应处理器。
	h := s.handlers[api]
	s.mu.Unlock()
	// trace 模拟 HTTP 传输已完成请求写出，以验证写请求送达后的不确定语义。
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.WroteRequest != nil && !strings.HasSuffix(api, "#nowrite") {
		trace.WroteRequest(httptrace.WroteRequestInfo{})
	}
	if h == nil {
		return goofishJSON(req, 200, `{"ret":["SUCCESS::调用成功"],"data":{}}`), nil
	}
	return h(n, data, req)
}

// last 返回指定 MTOP API 最近一次提交的业务 data 载荷。
func (s *goofishStub) last(api string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	// i 倒序扫描已记录调用以找到最近匹配接口。
	for i := len(s.calls) - 1; i >= 0; i-- {
		if s.calls[i].api == api {
			return s.calls[i].data
		}
	}
	return nil
}

// goofishJSON 构造携带 JSON 响应体和状态码的模拟 HTTP 响应。
func goofishJSON(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

// goofishClient 返回将网络传输替换为测试桩的 MTOP 客户端实例。
func goofishClient(stub *goofishStub) *ClientImpl {
	// client 是待测的真实 MTOP 客户端实现。
	client := NewClient()
	client.HTTPClient = &http.Client{Transport: stub}
	return client
}

// goofishTemplateDetail 是模拟的模板商品 editDetail（字段形状来自 PC 编辑页抓包记录）。
const goofishTemplateDetail = `{"ret":["SUCCESS::调用成功"],"data":{
 "itemId":"900000000001","itemStatus":"0","simpleItem":"true","quantity":"1","itemTypeStr":"b","freebies":"false",
 "itemTextDTO":{"title":"旧标题","desc":"旧标题\n\n旧正文","titleDescSeparate":"false"},
 "itemPriceDTO":{"priceInCent":"12000","origPriceInCent":"0"},
 "itemPostFeeDTO":{"canFreeShipping":"false","supportFreight":"false","onlyTakeSelf":"false","templateId":"0"},
 "itemCatDTO":{"catId":"50025461","catName":"游戏账号","channelCatId":"201453616","tbCatId":"50018588"},
 "itemLabelExtList":[{"propertyName":"分类","text":"成品号","properties":"p1##分类:v1##成品号"},{"propertyName":"游戏名称","text":"原神"},{"propertyName":"客户端","text":"全平台互通"}],
 "userRightsProtocols":[{"serviceCode":"SKILL_PLAY_NO_MIND","enable":"false"}],
 "imageInfoDOList":[{"url":"https://img.alicdn.com/old1.jpg","major":true,"widthSize":800,"heightSize":800}],
 "itemAddrDTO":{"prov":"浙江省","city":"杭州市","area":"余杭区","divisionId":"330110","gps":"30.1,120.1"},
 "redirectUrl":"","jumpUrl":""}}`

// goofishImagesN 生成指定数量的最小 JPEG 测试图片切片。
func goofishImagesN(n int) []PublishImage {
	// out 收集生成的测试图片载荷。
	out := make([]PublishImage, 0, n)
	// i 控制生成图片的循环序号。
	for i := 0; i < n; i++ {
		out = append(out, PublishImage{Filename: "a.jpg", ContentType: "image/jpeg", Data: []byte{0xff, 0xd8, 0xff}})
	}
	return out
}

// TestGoofishPublishFromTemplateMapsEditDetail 验证按模板发布完整映射类目、属性、运费、地址、文案与主图顺序。
func TestGoofishPublishFromTemplateMapsEditDetail(t *testing.T) {
	// stub 拦截 editDetail、图片上传与 publish 请求。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, goofishTemplateDetail), nil
	}
	stub.handlers[GoofishPublishAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, `{"ret":["SUCCESS::调用成功"],"data":{"itemId":"900000000777"}}`), nil
	}
	// paced 统计整条发布链路触发按账号节流的次数。
	paced := 0
	// res 和 err 保存模板发布返回的商品快照与错误。
	res, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{
		TemplateItemID: "900000000001", Title: "✅ 原神 满命胡桃", Description: "详情第一行\n第二行", PriceCents: 8850,
		Images: goofishImagesN(2), Pace: func(context.Context) error { paced++; return nil },
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if res.ItemID != "900000000777" || res.ItemURL != "https://www.goofish.com/item?id=900000000777" {
		t.Fatalf("result = %+v", res)
	}
	if paced != 4 { // editDetail + 2 uploads + publish
		t.Fatalf("pace calls = %d, want 4", paced)
	}
	// got 验证拉取模板详情时携带的 itemId。
	if got := stub.last(GoofishEditDetailAPI); got["itemId"] != "900000000001" {
		t.Fatalf("editDetail data = %#v", got)
	}
	// data 是最终发往发布接口的完整载荷。
	data := stub.last(GoofishPublishAPI)
	// ok 确认新发布请求中不包含原模板商品编号。
	if _, ok := data["itemId"]; ok {
		t.Fatal("publish 不能带模板 itemId")
	}
	// cat 提取发布载荷中的类目对象校验沿用字段。
	cat := data["itemCatDTO"].(map[string]any)
	if cat["catId"] != "50025461" || cat["channelCatId"] != "201453616" || cat["tbCatId"] != "50018588" {
		t.Fatalf("itemCatDTO = %#v", cat)
	}
	// labels 提取发布载荷中的扩展属性标签列表。
	if labels := data["itemLabelExtList"].([]any); len(labels) != 3 || labels[0].(map[string]any)["text"] != "成品号" {
		t.Fatalf("labels = %#v", labels)
	}
	// post 提取发布载荷中的运费对象校验布尔标准化。
	post := data["itemPostFeeDTO"].(map[string]any)
	if post["canFreeShipping"] != false || post["supportFreight"] != false || post["templateId"] != "0" {
		t.Fatalf("itemPostFeeDTO = %#v", post)
	}
	// addr 提取发布载荷中的发货地址对象校验沿用结果。
	if addr := data["itemAddrDTO"].(map[string]any); addr["divisionId"] != "330110" {
		t.Fatalf("itemAddrDTO = %#v", addr)
	}
	// text 提取发布载荷中的标题与组合描述校验格式。
	text := data["itemTextDTO"].(map[string]any)
	if text["title"] != "✅ 原神 满命胡桃" || text["desc"] != "✅ 原神 满命胡桃\n\n详情第一行\n第二行" || text["titleDescSeparate"] != false {
		t.Fatalf("itemTextDTO = %#v", text)
	}
	// price 提取发布载荷中的价格对象校验仅传 priceInCent。
	if price := data["itemPriceDTO"].(map[string]any); price["priceInCent"] != "8850" || len(price) != 1 {
		t.Fatalf("itemPriceDTO = %#v", price)
	}
	// images 提取发布载荷中的图片列表校验主图标记与上传顺序。
	images := data["imageInfoDOList"].([]any)
	if len(images) != 2 || images[0].(map[string]any)["major"] != true || images[1].(map[string]any)["major"] != false || images[0].(map[string]any)["url"] != "https://img.alicdn.com/up1.jpg" {
		t.Fatalf("images = %#v", images)
	}
	if data["quantity"] != "1" || data["simpleItem"] != "true" || data["freebies"] != false || data["sourceId"] != "pcMainPublish" || data["publishScene"] != "pcMainPublish" {
		t.Fatalf("scalars = %#v", data)
	}
	// protocols 提取服务协议数组校验 enable 已转为布尔值。
	if protocols := data["userRightsProtocols"].([]any); protocols[0].(map[string]any)["enable"] != false {
		t.Fatalf("protocols = %#v", protocols)
	}
}

// TestGoofishPublishFromStaticTemplatePayloadSkipsEditDetail 验证使用静态模板发布跳过 editDetail 且校验模板完整性。
func TestGoofishPublishFromStaticTemplatePayloadSkipsEditDetail(t *testing.T) {
	// stub 拦截图片上传与发布请求并统计 editDetail 调用次数。
	stub := newGoofishStub()
	stub.handlers[GoofishPublishAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, `{"ret":["SUCCESS::调用成功"],"data":{"itemId":"900000000888"}}`), nil
	}
	// paced 统计免模板发布触发的节流次数（不含 editDetail）。
	paced := 0
	// res 和 err 保存静态模板发布的返回结果。
	res, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{
		TemplatePayload: map[string]any{
			"freebies":    false,
			"itemTypeStr": "b",
			"quantity":    "1",
			"simpleItem":  "true",
			"itemTextDTO": map[string]any{"titleDescSeparate": false},
			"itemCatDTO": map[string]any{
				"catId":        "50023914",
				"catName":      "成品号",
				"channelCatId": "202032502",
				"tbCatId":      "201931803",
			},
			"itemPostFeeDTO": map[string]any{
				"canFreeShipping": false,
				"supportFreight":  false,
				"onlyTakeSelf":    false,
				"templateId":      "0",
			},
			"itemLabelExtList": []any{
				map[string]any{"propertyId": "-10000", "text": "成品号"},
				map[string]any{"propertyId": "226419188", "text": "原神"},
			},
			"userRightsProtocols": []any{
				map[string]any{"serviceCode": "FAST_DELIVERY_24_HOUR", "enable": false},
			},
		},
		Title: "原神 静态模板首单", Description: "无需模板商品", PriceCents: 19900,
		Images: goofishImagesN(2), Pace: func(context.Context) error { paced++; return nil },
	})
	if err != nil {
		t.Fatalf("publish with static payload: %v", err)
	}
	if res.ItemID != "900000000888" {
		t.Fatalf("result = %+v", res)
	}
	if stub.counts[GoofishEditDetailAPI] != 0 {
		t.Fatalf("editDetail called %d times, want 0", stub.counts[GoofishEditDetailAPI])
	}
	if paced != 3 { // 2 uploads + publish (no editDetail)
		t.Fatalf("pace calls = %d, want 3", paced)
	}
	// data 提取发往发布接口的最终载荷。
	data := stub.last(GoofishPublishAPI)
	// hasAddr 确认静态模板未给发货地时不附带 itemAddrDTO。
	if _, hasAddr := data["itemAddrDTO"]; hasAddr {
		t.Fatalf("静态模板未提供 itemAddrDTO 时不应带发货地: %#v", data["itemAddrDTO"])
	}
	// cat 校验静态模板类目字段原样透传。
	cat := data["itemCatDTO"].(map[string]any)
	if cat["catId"] != "50023914" || cat["channelCatId"] != "202032502" || cat["tbCatId"] != "201931803" {
		t.Fatalf("itemCatDTO = %#v", cat)
	}
	// err 验证同时缺少模板商品 ID 与静态模板载荷时返回 invalid。
	if _, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{
		Title: "缺少模板", PriceCents: 100, Images: goofishImagesN(1),
	}); goofishKind(t, err) != GoofishErrInvalid {
		t.Fatalf("missing both template_item_id and template_payload should be invalid, got %v", err)
	}
	// err 验证静态模板缺少 channelCatId 时返回 invalid。
	if _, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{
		TemplatePayload: map[string]any{"itemCatDTO": map[string]any{"catId": "50023914"}},
		Title:           "缺 channelCatId", PriceCents: 100, Images: goofishImagesN(1),
	}); goofishKind(t, err) != GoofishErrInvalid {
		t.Fatalf("incomplete static template should be invalid, got %v", err)
	}
}

// goofishKind 从错误链提取 *GoofishError 的分类值，失败时立即终止测试。
func goofishKind(t *testing.T, err error) GoofishErrorKind {
	t.Helper()
	// gerr 接收解包后的货源台 MTOP 结构化错误。
	var gerr *GoofishError
	if !errors.As(err, &gerr) {
		t.Fatalf("err = %#v, want *GoofishError", err)
	}
	return gerr.Kind
}

// TestGoofishPublishErrorClassification 验证发布阶段各类业务拒绝、系统异常、风控与会话过期的分类及不重试约束。
func TestGoofishPublishErrorClassification(t *testing.T) {
	// cases 覆盖发布接口常见的拒绝、不确定、风控与会话失效响应样本。
	cases := []struct {
		name    string
		publish func(*http.Request) (*http.Response, error)
		want    GoofishErrorKind
		message string
	}{
		{name: "business rejection", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["FAIL_BIZ_ITEM_TITLE_ILLEGAL::标题包含违规内容"],"data":{}}`), nil
		}, want: GoofishErrRejected, message: "标题包含违规内容"},
		{name: "custom business code", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["IDLE_PUBLISH_LIMIT::今日发布数量已达上限"],"data":{}}`), nil
		}, want: GoofishErrRejected, message: "今日发布数量已达上限"},
		{name: "system error", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["FAIL_SYS_SERVICE_UNAVAILABLE::服务不可用"]}`), nil
		}, want: GoofishErrUncertain},
		{name: "gateway flow limit", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["FAIL_SYS_FLOWLIMIT::哎哟喂"]}`), nil
		}, want: GoofishErrRejected},
		{name: "http 502", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 502, `{"ret":[]}`), nil
		}, want: GoofishErrUncertain},
		{name: "non json 504", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 504, `<html>gateway timeout</html>`), nil
		}, want: GoofishErrUncertain},
		{name: "connection reset after write", publish: func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection reset by peer")
		}, want: GoofishErrUncertain},
		{name: "success without item id", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["SUCCESS::调用成功"],"data":{}}`), nil
		}, want: GoofishErrUncertain},
		{name: "rgv587", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["RGV587_ERROR::SM::哎哟喂,被挤爆啦"],"data":{"url":"https://punish.example/captcha"}}`), nil
		}, want: GoofishErrRisk},
		{name: "punish html", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `<html><script>window.location='https://h5api.m.goofish.com/punish?x5secdata=xx'</script></html>`), nil
		}, want: GoofishErrRisk},
		{name: "user validate", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["FAIL_SYS_USER_VALIDATE::请完成验证"]}`), nil
		}, want: GoofishErrRisk},
		{name: "session expired", publish: func(r *http.Request) (*http.Response, error) {
			return goofishJSON(r, 200, `{"ret":["FAIL_SYS_SESSION_EXPIRED::Session过期"]}`), nil
		}, want: GoofishErrSessionExpired},
	}
	// tc 逐条执行发布异常样本并验证分类与调用次数。
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// stub 为当前子用例提供独立的请求记录器。
			stub := newGoofishStub()
			stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
				return goofishJSON(req, 200, goofishTemplateDetail), nil
			}
			stub.handlers[GoofishPublishAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) { return tc.publish(req) }
			// err 保存发布返回的结构化错误。
			_, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{
				TemplateItemID: "1", Title: "t", PriceCents: 100, Images: goofishImagesN(1),
			})
			// got 提取实际错误分类与预期比对。
			if got := goofishKind(t, err); got != tc.want {
				t.Fatalf("kind = %s, want %s (err=%v)", got, tc.want, err)
			}
			if tc.message != "" && !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("message %q 不含闲鱼原文 %q", err.Error(), tc.message)
			}
			if stub.counts[GoofishPublishAPI] != 1 {
				t.Fatalf("publish 调用 %d 次，风控/拒绝/不明都不能重试", stub.counts[GoofishPublishAPI])
			}
		})
	}
}

// TestGoofishTransportErrorBeforeWriteIsUpstreamUnreachable 验证请求尚未写出或前置 editDetail 超时归类为 upstream_unreachable 并剥离签名查询串。
func TestGoofishTransportErrorBeforeWriteIsUpstreamUnreachable(t *testing.T) {
	// stub 构造基础客户端随后覆写为直接建连失败的传输层。
	stub := newGoofishStub()
	// client 是注入拒绝建连传输层的 MTOP 客户端。
	client := goofishClient(stub)
	client.HTTPClient = &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}
	// err 保存下架未发出时的传输错误。
	err := client.GoofishDownshelf(context.Background(), goofishTestCookies, "1", nil)
	// got 验证未写出请求被判定为 upstream_unreachable。
	if got := goofishKind(t, err); got != GoofishErrUpstreamUnreachable {
		t.Fatalf("kind = %s, want upstream_unreachable（请求没写出）", got)
	}
	if strings.Contains(err.Error(), "sign=") || strings.Contains(err.Error(), "appKey=") {
		t.Fatalf("error leaked signed query params: %v", err)
	}
	// price 是编辑调用的目标价格，验证 editDetail 超时在编辑前也保留 upstream_unreachable。
	price := int64(9900)
	_, editErr := client.GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "1", PriceCents: &price})
	if got := goofishKind(t, editErr); got != GoofishErrUpstreamUnreachable {
		t.Fatalf("editDetail timeout kind = %s, want upstream_unreachable (err=%v)", got, editErr)
	}
	if !strings.Contains(editErr.Error(), "读取商品详情失败，商品没有修改") {
		t.Fatalf("editDetail timeout message missing stage prefix: %v", editErr)
	}
	// transport 验证直连传输已禁用 HTTP/2 且限制空闲连接存活时间，避免长连接静默僵死。
	transport := directGatewayTransport()
	if transport.ForceAttemptHTTP2 || transport.TLSNextProto == nil || len(transport.TLSNextProto) != 0 {
		t.Fatalf("directGatewayTransport must disable HTTP/2: ForceAttemptHTTP2=%v TLSNextProto=%v", transport.ForceAttemptHTTP2, transport.TLSNextProto)
	}
	if transport.IdleConnTimeout != directIdleConnTimeout {
		t.Fatalf("IdleConnTimeout = %v, want %v", transport.IdleConnTimeout, directIdleConnTimeout)
	}
}

// TestGoofishTokenExpiredIsResignedAndRetried 验证网关返回令牌过期并下发新 Cookie 时会自动重签重试成功。
func TestGoofishTokenExpiredIsResignedAndRetried(t *testing.T) {
	// stub 首次返回令牌过期并下发新 _m_h5_tk，第二次返回成功。
	stub := newGoofishStub()
	stub.handlers[GoofishDownshelfAPI] = func(n int, _ map[string]any, req *http.Request) (*http.Response, error) {
		if n == 1 {
			// resp 携带网关下发的新令牌 Set-Cookie 头。
			resp := goofishJSON(req, 200, `{"ret":["FAIL_SYS_TOKEN_EXOIRED::令牌过期"]}`)
			resp.Header.Add("Set-Cookie", "_m_h5_tk=new_456; Path=/; Domain=.goofish.com")
			return resp, nil
		}
		return goofishJSON(req, 200, `{"ret":["SUCCESS::调用成功"],"data":{"success":true}}`), nil
	}
	// err 验证下架在自动重签后成功完成。
	if err := goofishClient(stub).GoofishDownshelf(context.Background(), goofishTestCookies, "42", nil); err != nil {
		t.Fatalf("downshelf: %v", err)
	}
	if stub.counts[GoofishDownshelfAPI] != 2 {
		t.Fatalf("downshelf 调用 %d 次，want 2", stub.counts[GoofishDownshelfAPI])
	}
	// got 校验下架提交载荷仅含目标商品编号。
	if got := stub.last(GoofishDownshelfAPI); got["itemId"] != "42" || len(got) != 1 {
		t.Fatalf("downshelf data = %#v", got)
	}
}

// TestGoofishTemplateProblemsAreInvalid 验证模板不存在、多规格或缺类目时在上传和发布前拦截并返回 invalid。
func TestGoofishTemplateProblemsAreInvalid(t *testing.T) {
	// cases 定义三类不可复用模板的 editDetail 模拟响应体。
	cases := map[string]string{
		"not found": `{"ret":["FAIL_BIZ_ITEM_NOT_EXIST::商品不存在"]}`,
		"multi sku": strings.Replace(goofishTemplateDetail, `"redirectUrl":""`, `"itemSkuList":[{"priceInCent":"100"}],"redirectUrl":""`, 1),
		"no cat":    strings.Replace(goofishTemplateDetail, `"catId":"50025461"`, `"catId":""`, 1),
	}
	// name 和 body 逐项验证不可用模板被前置拒绝。
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			// stub 返回当前子用例的异常模板响应。
			stub := newGoofishStub()
			stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
				return goofishJSON(req, 200, body), nil
			}
			// err 保存前置校验返回的错误。
			_, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{TemplateItemID: "1", Title: "t", PriceCents: 100, Images: goofishImagesN(1)})
			// got 验证错误分类为 invalid。
			if got := goofishKind(t, err); got != GoofishErrInvalid {
				t.Fatalf("kind = %s, want invalid", got)
			}
			if stub.uploads != 0 || stub.counts[GoofishPublishAPI] != 0 {
				t.Fatal("模板不可用时不能上传图片或发布")
			}
		})
	}
}

// TestGoofishUploadFailureMeansNotPublished 验证图片上传中途失败时立即中止发布并归类为 rejected。
func TestGoofishUploadFailureMeansNotPublished(t *testing.T) {
	// stub 模拟第 2 张图片上传返回 HTTP 500。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, goofishTemplateDetail), nil
	}
	stub.handlers["upload"] = func(n int, _ map[string]any, req *http.Request) (*http.Response, error) {
		if n == 2 {
			return goofishJSON(req, 500, `oops`), nil
		}
		return goofishJSON(req, 200, `{"object":{"url":"https://img.alicdn.com/x.jpg","pix":"1x1"}}`), nil
	}
	// err 保存第 2 张图片上传失败后的返回错误。
	_, err := goofishClient(stub).GoofishPublishFromTemplate(context.Background(), goofishTestCookies, GoofishPublishRequest{TemplateItemID: "1", Title: "t", PriceCents: 100, Images: goofishImagesN(3)})
	// got 验证错误分类为 rejected 且提示具体失败张数。
	if got := goofishKind(t, err); got != GoofishErrRejected || !strings.Contains(err.Error(), "第 2 张") {
		t.Fatalf("kind = %s err=%v", got, err)
	}
	if stub.counts[GoofishPublishAPI] != 0 {
		t.Fatal("上传失败后不能发布")
	}
}

// TestGoofishEditPayload 验证编辑商品时只透传白名单字段、按规则清理过低原价并更新标题与图片。
func TestGoofishEditPayload(t *testing.T) {
	// detail 构造原价为 9000 分的模板商品详情。
	detail := strings.Replace(goofishTemplateDetail, `"origPriceInCent":"0"`, `"origPriceInCent":"9000"`, 1)
	// stub 拦截 editDetail、图片上传和 edit 请求。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, detail), nil
	}
	// title 和 price 指定本次编辑提交的新标题与新售价（分）。
	title, price := "新标题", int64(9900)
	// res 和 err 保存编辑成功返回的最新商品快照。
	res, err := goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{
		ItemID: "900000000001", Title: &title, PriceCents: &price, Images: goofishImagesN(2),
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	// data 提取发往编辑接口的完整提交载荷。
	data := stub.last(GoofishEditAPI)
	if data["itemId"] != "900000000001" || data["bizcode"] != "pcMainPublish" || data["publishScene"] != "pcMainPublish" || data["sourceId"] != "pcMainPublish" || data["uniqueCode"] == "" {
		t.Fatalf("ids = %#v", data)
	}
	// ok 确认非白名单字段 redirectUrl 已被剥离。
	if _, ok := data["redirectUrl"]; ok {
		t.Fatal("edit 只能带白名单字段")
	}
	// text 校验替换标题后保留原正文内容。
	text := data["itemTextDTO"].(map[string]any)
	if text["title"] != "新标题" || text["desc"] != "新标题\n\n旧正文" || text["titleDescSeparate"] != false {
		t.Fatalf("itemTextDTO = %#v", text)
	}
	// priceDTO 校验新售价已生效且低于售价的原价字段已被移除。
	priceDTO := data["itemPriceDTO"].(map[string]any)
	if priceDTO["priceInCent"] != "9900" {
		t.Fatalf("itemPriceDTO = %#v", priceDTO)
	}
	// ok 确认低于新售价的 origPriceInCent 已被删除。
	if _, ok := priceDTO["origPriceInCent"]; ok {
		t.Fatal("原价低于新售价时应去掉")
	}
	// images 校验替换后的新上传图片列表。
	images := data["imageInfoDOList"].([]any)
	if len(images) != 2 || images[0].(map[string]any)["url"] != "https://img.alicdn.com/up1.jpg" {
		t.Fatalf("images = %#v", images)
	}
	// cat 校验原有类目字段未被修改。
	if cat := data["itemCatDTO"].(map[string]any); cat["catId"] != "50025461" {
		t.Fatalf("cat = %#v", cat)
	}
	// labels 校验原有属性标签数组完整保留。
	if labels := data["itemLabelExtList"].([]any); len(labels) != 3 {
		t.Fatalf("labels = %#v", labels)
	}
	// post 校验运费字段保持布尔标准化。
	if post := data["itemPostFeeDTO"].(map[string]any); post["supportFreight"] != false {
		t.Fatalf("post = %#v", post)
	}
	if res.Title != "新标题" || res.PriceCents != 9900 || res.ImageURL != "https://img.alicdn.com/up1.jpg" {
		t.Fatalf("result = %+v", res)
	}
}

// TestGoofishEditKeepsUntouchedFields 验证仅修改正文时保留原标题、原价格与原图片且不触发图片上传。
func TestGoofishEditKeepsUntouchedFields(t *testing.T) {
	// stub 返回固定商品详情并记录编辑请求。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, goofishTemplateDetail), nil
	}
	// body 是本次局部更新传入的新商品正文。
	body := "新正文"
	// err 验证仅改正文时编辑成功。
	if _, err := goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "9", Description: &body}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	// data 提取发往编辑接口的提交载荷。
	data := stub.last(GoofishEditAPI)
	// text 确认原标题得以保留而正文已更新。
	if text := data["itemTextDTO"].(map[string]any); text["title"] != "旧标题" || text["desc"] != "旧标题\n\n新正文" {
		t.Fatalf("text = %#v", text)
	}
	// price 确认未传价格时保持原售价不变。
	if price := data["itemPriceDTO"].(map[string]any); price["priceInCent"] != "12000" {
		t.Fatalf("price = %#v", price)
	}
	// images 确认未传图片时保留原有图片列表。
	if images := data["imageInfoDOList"].([]any); len(images) != 1 || images[0].(map[string]any)["url"] != "https://img.alicdn.com/old1.jpg" {
		t.Fatalf("images = %#v", images)
	}
	if stub.uploads != 0 {
		t.Fatal("没给图片不应上传")
	}
}

// TestGoofishEditNotFoundAndUncertain 验证编辑前查详情失败与编辑提交超时对应的错误分类。
func TestGoofishEditNotFoundAndUncertain(t *testing.T) {
	// stub 模拟商品不存在时的 editDetail 响应。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, `{"ret":["FAIL_BIZ_ITEM_NOT_EXIST::宝贝不存在"]}`), nil
	}
	// title 是编辑请求传入的占位新标题。
	title := "x"
	// err 保存编辑不存在商品时的返回错误。
	_, err := goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "9", Title: &title})
	// got 验证不存在商品归类为 not_found。
	if got := goofishKind(t, err); got != GoofishErrNotFound {
		t.Fatalf("kind = %s", got)
	}

	stub = newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 503, `{"ret":["FAIL_SYS_SERVICE_UNAVAILABLE::x"]}`), nil
	}
	_, err = goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "9", Title: &title})
	// got 验证编辑前拉取详情 503 仍归类为 rejected 而非 uncertain。
	if got := goofishKind(t, err); got != GoofishErrRejected {
		t.Fatalf("editDetail 失败时编辑请求还没发，kind = %s want rejected", got)
	}

	stub = newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, goofishTemplateDetail), nil
	}
	stub.handlers[GoofishEditAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, `{"ret":["FAIL_SYS_HSF_ASYNC_TIMEOUT::超时"]}`), nil
	}
	_, err = goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "9", Title: &title})
	// got 验证编辑写请求触发系统超时后归类为 uncertain。
	if got := goofishKind(t, err); got != GoofishErrUncertain {
		t.Fatalf("kind = %s want uncertain", got)
	}
}

// TestGoofishDownshelfClassification 验证下架接口对成功、已下架、不存在、业务拒绝与系统超时的分类结果。
func TestGoofishDownshelfClassification(t *testing.T) {
	// cases 定义下架响应体样本及其预期错误分类。
	cases := []struct {
		body string
		want GoofishErrorKind
	}{
		{`{"ret":["SUCCESS::调用成功"],"data":{"success":true}}`, ""},
		{`{"ret":["FAIL_BIZ_ITEM_STATUS_ERROR::宝贝已下架"]}`, GoofishErrAlreadyOffShelf},
		{`{"ret":["FAIL_BIZ_ITEM_NOT_EXIST::宝贝不存在"]}`, GoofishErrNotFound},
		{`{"ret":["FAIL_BIZ_NO_PERMISSION::操作失败"]}`, GoofishErrRejected},
		{`{"ret":["SUCCESS::调用成功"],"data":{"success":false,"errorMsg":"操作过于频繁"}}`, GoofishErrRejected},
		{`{"ret":["FAIL_SYS_SERVICE_TIMEOUT::超时"]}`, GoofishErrUncertain},
	}
	// tc 逐条验证下架响应分类。
	for _, tc := range cases {
		// stub 返回当前样本的下架响应体。
		stub := newGoofishStub()
		stub.handlers[GoofishDownshelfAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
			return goofishJSON(req, 200, tc.body), nil
		}
		// err 保存调用下架接口返回的错误。
		err := goofishClient(stub).GoofishDownshelf(context.Background(), goofishTestCookies, "42", nil)
		if tc.want == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.body, err)
			}
			continue
		}
		// got 提取错误分类并与预期核对。
		if got := goofishKind(t, err); got != tc.want {
			t.Fatalf("%s: kind = %s want %s", tc.body, got, tc.want)
		}
	}
}

// TestGoofishOnSalePage 验证在售商品分页接口的参数传递、卡片解析与状态映射。
func TestGoofishOnSalePage(t *testing.T) {
	// stub 返回包含两张卡片且带 nextPage=true 的在售分页响应。
	stub := newGoofishStub()
	stub.handlers[GoofishItemListAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, `{"ret":["SUCCESS::调用成功"],"data":{"nextPage":true,"cardList":[
			{"cardType":1003,"cardData":{"id":"11","title":"商品一","itemStatus":0,"priceInfo":{"price":"88.5"},"detailParams":{"itemId":"11"}}},
			{"cardType":1003,"cardData":{"id":"12","title":"商品二","itemStatus":1,"priceInfo":{"price":"10"},"detailParams":{"itemId":"12"}}}]}}`), nil
	}
	// page 和 err 保存拉取第 2 页在售商品的结果。
	page, err := goofishClient(stub).GoofishOnSalePage(context.Background(), goofishTestCookies, 2, nil)
	if err != nil {
		t.Fatalf("on sale: %v", err)
	}
	if !page.HasMore || len(page.Items) != 2 || page.Items[0] != (GoofishOnSaleItem{ItemID: "11", Title: "商品一", Price: "88.5", Status: "on_sale"}) || page.Items[1].Status != "item_status_1" {
		t.Fatalf("page = %+v", page)
	}
	// data 校验发往在售列表接口的 userId、分组名与页码参数。
	data := stub.last(GoofishItemListAPI)
	if data["userId"] != "2200000001" || data["groupName"] != "在售" || data["pageNumber"] != float64(2) {
		t.Fatalf("data = %#v", data)
	}
}

// TestGoofishComposeAndSplitText 验证商品标题与正文的拼接去重以及反向拆分逻辑。
func TestGoofishComposeAndSplitText(t *testing.T) {
	// got 验证普通标题与正文之间以空行拼接。
	if got := goofishComposeText("标题", "正文"); got != "标题\n\n正文" {
		t.Fatalf("compose = %q", got)
	}
	// got 验证正文首行已含标题时不再重复拼接。
	if got := goofishComposeText("标题", "标题\n\n正文"); got != "标题\n\n正文" {
		t.Fatalf("compose dup = %q", got)
	}
	// got 验证正文为空白时仅返回标题。
	if got := goofishComposeText("标题", "  "); got != "标题" {
		t.Fatalf("compose empty = %q", got)
	}
	// title 和 body 验证空标题场景自动提取首行作为标题。
	if title, body := goofishSplitText("", "第一行\n\n正文\n第三行"); title != "第一行" || body != "正文\n第三行" {
		t.Fatalf("split = %q %q", title, body)
	}
	// title 和 body 验证首行与标题不一致时保留完整原文作为正文。
	if title, body := goofishSplitText("别的标题", "第一行\n正文"); title != "别的标题" || body != "第一行\n正文" {
		t.Fatalf("split mismatch = %q %q", title, body)
	}
}

// TestGoofishPaceErrorStopsBeforeSending 验证下架前节流失败不会向平台发出任何请求。
func TestGoofishPaceErrorStopsBeforeSending(t *testing.T) {
	// stub 记录是否产生任何误发的网络调用。
	stub := newGoofishStub()
	// err 保存节流函数返回超时时的下架错误。
	err := goofishClient(stub).GoofishDownshelf(context.Background(), goofishTestCookies, "42", func(context.Context) error { return context.DeadlineExceeded })
	// got 验证未发出的节流超时归类为 upstream_unreachable。
	if got := goofishKind(t, err); got != GoofishErrUpstreamUnreachable {
		t.Fatalf("kind = %s", got)
	}
	if len(stub.calls) != 0 {
		t.Fatal("节流失败时不能发请求")
	}
}

// TestGoofishSeparateTitleKeepsDescBodyOnly 验证标题与正文分离模式下修改标题不会往 desc 头部注入标题。
func TestGoofishSeparateTitleKeepsDescBodyOnly(t *testing.T) {
	// stub 返回 titleDescSeparate=true 的商品详情。
	stub := newGoofishStub()
	stub.handlers[GoofishEditDetailAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
		return goofishJSON(req, 200, strings.Replace(goofishTemplateDetail, `"desc":"旧标题\n\n旧正文","titleDescSeparate":"false"`, `"desc":"旧正文","titleDescSeparate":"true"`, 1)), nil
	}
	// title 是本次更新提交的新标题。
	title := "新标题"
	// err 验证编辑成功。
	if _, err := goofishClient(stub).GoofishEditItem(context.Background(), goofishTestCookies, GoofishEditRequest{ItemID: "9", Title: &title}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	// text 确认分离模式下 desc 仅保留旧正文而不混入新标题。
	if text := stub.last(GoofishEditAPI)["itemTextDTO"].(map[string]any); text["title"] != "新标题" || text["desc"] != "旧正文" || text["titleDescSeparate"] != true {
		t.Fatalf("text = %#v", text)
	}
}

// TestGoofishPolishClassification 验证擦亮主备接口切换、当日已擦亮识别、风控阻断及结果不明语义。
func TestGoofishPolishClassification(t *testing.T) {
	// cases 穷举主备擦亮接口的成功、幂等已擦亮、拒绝、风控、失效与超时组合。
	cases := []struct {
		name        string
		primary     string
		backup      string
		wantAlready bool
		want        GoofishErrorKind
		wantPrimary int
		wantBackup  int
	}{
		{"主接口成功", `{"ret":["SUCCESS::调用成功"],"data":{}}`, "", false, "", 1, 0},
		{"今天已擦亮", `{"ret":["FAIL_BIZ_IDLEITEM_POLISH_AGAIN::一天只能擦亮一次"]}`, "", true, "", 1, 0},
		{"data.success=false 已擦亮", `{"ret":["SUCCESS::调用成功"],"data":{"success":false,"errorMsg":"宝贝已经擦亮过了"}}`, "", true, "", 1, 0},
		{"主接口拒绝备用成功", `{"ret":["FAIL_SYS_API_NOT_FOUNDED::API不存在"]}`, `{"ret":["SUCCESS::调用成功"],"data":{}}`, false, "", 1, 1},
		{"备用说已擦亮", `{"ret":["FAIL_BIZ_X::失败"]}`, `{"ret":["FAIL_BIZ_POLISH_DUPLICATE::已经擦亮"]}`, true, "", 1, 1},
		{"商品不在售", `{"ret":["FAIL_BIZ_ITEM_STATUS_ERROR::宝贝已下架，不能擦亮"]}`, `{"ret":["FAIL_BIZ_ITEM_STATUS_ERROR::宝贝已下架，不能擦亮"]}`, false, GoofishErrRejected, 1, 1},
		{"商品不存在", `{"ret":["FAIL_BIZ_ITEM_NOT_EXIST::宝贝不存在"]}`, `{"ret":["FAIL_BIZ_ITEM_NOT_EXIST::宝贝不存在"]}`, false, GoofishErrNotFound, 1, 1},
		{"主接口不明备用拒绝", `{"ret":["FAIL_SYS_SERVICE_TIMEOUT::超时"]}`, `{"ret":["FAIL_BIZ_X::失败"]}`, false, GoofishErrUncertain, 1, 1},
		{"两个都不明", `{"ret":["FAIL_SYS_SERVICE_TIMEOUT::超时"]}`, `{"ret":["FAIL_SYS_SERVICE_TIMEOUT::超时"]}`, false, GoofishErrUncertain, 1, 1},
		{"风控不走备用", `{"ret":["RGV587_ERROR::SM::哎哟喂,被挤爆啦"]}`, "", false, GoofishErrRisk, 1, 0},
		{"登录失效不走备用", `{"ret":["FAIL_SYS_SESSION_EXPIRED::Session过期"]}`, "", false, GoofishErrSessionExpired, 1, 0},
	}
	// tc 逐条执行主备擦亮组合用例。
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// stub 分别为擦亮主接口与备用接口返回预设响应。
			stub := newGoofishStub()
			stub.handlers[GoofishPolishAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
				return goofishJSON(req, 200, tc.primary), nil
			}
			stub.handlers[GoofishPolishBackupAPI] = func(_ int, _ map[string]any, req *http.Request) (*http.Response, error) {
				return goofishJSON(req, 200, tc.backup), nil
			}
			// already 和 err 保存擦亮执行的幂等标记与分类错误。
			already, err := goofishClient(stub).GoofishPolish(context.Background(), goofishTestCookies, "42", nil)
			if tc.want == "" {
				if err != nil || already != tc.wantAlready {
					t.Fatalf("already=%v err=%v", already, err)
				}
			} else if got := /* got 提取擦亮失败分类与预期核对。 */ goofishKind(t, err); got != tc.want {
				t.Fatalf("kind = %s want %s (%v)", got, tc.want, err)
			}
			if stub.counts[GoofishPolishAPI] != tc.wantPrimary || stub.counts[GoofishPolishBackupAPI] != tc.wantBackup {
				t.Fatalf("调用次数 primary=%d backup=%d", stub.counts[GoofishPolishAPI], stub.counts[GoofishPolishBackupAPI])
			}
			// got 验证主擦亮接口提交的商品编号载荷。
			if got := stub.last(GoofishPolishAPI); got["itemId"] != "42" || len(got) != 1 {
				t.Fatalf("polish data = %#v", got)
			}
		})
	}
}

// TestGoofishPolishPaceErrorStopsBeforeSending 验证擦亮前节流失败或空商品 ID 会拦截请求发出。
func TestGoofishPolishPaceErrorStopsBeforeSending(t *testing.T) {
	// stub 记录是否误发擦亮网络请求。
	stub := newGoofishStub()
	// err 保存节流函数返回超时时的擦亮错误。
	_, err := goofishClient(stub).GoofishPolish(context.Background(), goofishTestCookies, "42", func(context.Context) error { return context.DeadlineExceeded })
	// got 验证节流中断归类为 upstream_unreachable。
	if got := goofishKind(t, err); got != GoofishErrUpstreamUnreachable {
		t.Fatalf("kind = %s", got)
	}
	if len(stub.calls) != 0 {
		t.Fatal("节流失败时不能发请求")
	}
	// err 验证空白 item_id 在发请求前返回 invalid。
	if _, err := goofishClient(stub).GoofishPolish(context.Background(), goofishTestCookies, " ", nil); goofishKind(t, err) != GoofishErrInvalid {
		t.Fatalf("空 item_id err = %v", err)
	}
}
