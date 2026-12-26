package mtop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFetchRefundListPageContextParsesItemsAndButtons 验证退款列表分页解析订单字段、总数以及可同意按钮标记。
func TestFetchRefundListPageContextParsesItemsAndButtons(t *testing.T) {
	// seenAPI、seenData 和 seenBiz 记录模拟网关接收到的接口名、请求体与站点业务头。
	var seenAPI, seenData, seenBiz string
	// server 模拟返回嵌套 data.data 退款列表的本地 MTOP 网关。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPI = r.URL.Query().Get("api")
		seenBiz = r.Header.Get("idle_site_biz_code")
		// err 保存解析表单请求体失败时的测试中断错误。
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		seenData = r.PostForm.Get("data")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ret": ["SUCCESS::调用成功"],
			"data": {
				"data": {
					"nextPage": "true",
					"totalCount": "2",
					"items": [
						{
							"commonData": {"orderId": "5127907104039114743", "consignTime": ""},
							"refundInfoVO": {"refundId": "90011223344", "refundStatus": "1", "refundStatusDesc": "退款待处理"},
							"priceVO": {"refundFee": "274.00"},
							"rightVO": {"btnList": [{"code": "viewRefundDetail"}, {"code": "agreeRefundApply"}]}
						}
					]
				}
			}
		}`))
	}))
	defer server.Close()

	// client 是指向本地模拟退款网关的 MTOP 客户端。
	client := &ClientImpl{HTTPClient: server.Client(), RefundListURL: server.URL + "/"}
	// page 和 err 保存拉取并解析第一页退款列表的结果。
	page, _, err := client.FetchRefundListPageContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", 1, 20)
	if err != nil {
		t.Fatalf("FetchRefundListPageContext error = %v", err)
	}
	if seenAPI != "mtop.taobao.idle.merchant.refund.list" {
		t.Fatalf("api = %q", seenAPI)
	}
	if seenBiz != "COMMONPRO" {
		t.Fatalf("idle_site_biz_code = %q", seenBiz)
	}
	// payload 解码网关收到的 data 请求体以校验查询参数。
	var payload map[string]any
	// err 保存反序列化请求体 JSON 失败原因。
	if err := json.Unmarshal([]byte(seenData), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["queryType"] != "refund" {
		t.Fatalf("queryType = %v", payload["queryType"])
	}
	if !page.NextPage || page.TotalCount != 2 || len(page.Items) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	// item 是解析出的首条退款申请摘要。
	item := page.Items[0]
	if item.RefundID != "90011223344" || item.OrderID != "5127907104039114743" || !item.CanAgree || item.ConsignTime != "" {
		t.Fatalf("unexpected item: %+v", item)
	}
}

// TestQueryRefundVerifyContextParsesVerifyURLAndToken 验证退款核身查询在需核身、免核身与空响应下的解析行为。
func TestQueryRefundVerifyContextParsesVerifyURLAndToken(t *testing.T) {
	// seenAPI 和 seenData 记录模拟网关收到的接口名与请求载荷。
	var seenAPI, seenData string
	// mode 控制模拟网关切换返回需核身、直出令牌或空结果。
	mode := "verify_required"
	// server 模拟支付宝核身查询 MTOP 网关。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPI = r.URL.Query().Get("api")
		_ = r.ParseForm()
		seenData = r.PostForm.Get("data")
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "verify_required":
			_, _ = w.Write([]byte(`{"ret":["SUCCESS::调用成功"],"data":{"data":{"verifyUrl":"https://auth.alipay.com/verify?id=1","token":"tok-abc"}}}`))
		case "no_verify":
			_, _ = w.Write([]byte(`{"ret":["SUCCESS::调用成功"],"data":{"authToken":"tok-direct"}}`))
		default:
			_, _ = w.Write([]byte(`{"ret":["SUCCESS::调用成功"],"data":{}}`))
		}
	}))
	defer server.Close()

	// client 是指向本地模拟核身网关的 MTOP 客户端。
	client := &ClientImpl{HTTPClient: server.Client(), RefundVerifyQueryURL: server.URL + "/"}
	// res 和 err 保存首次需核身模式下的查询结果。
	res, _, err := client.QueryRefundVerifyContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223344")
	if err != nil {
		t.Fatalf("QueryRefundVerifyContext error = %v", err)
	}
	if seenAPI != "mtop.idle.alipay.verify.url.query" {
		t.Fatalf("api = %q", seenAPI)
	}
	// payload 解码核身查询请求体校验 bizId 与 scene 字段。
	var payload map[string]any
	// err 保存解码请求体 JSON 失败原因。
	if err := json.Unmarshal([]byte(seenData), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["bizId"] != "90011223344" || payload["scene"] != "REFUND_PC" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if res.VerifyURL != "https://auth.alipay.com/verify?id=1" || res.AuthToken != "tok-abc" {
		t.Fatalf("unexpected res: %+v", res)
	}

	mode = "no_verify"
	res, _, err = client.QueryRefundVerifyContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223344")
	if err != nil || res.VerifyURL != "" || res.AuthToken != "tok-direct" {
		t.Fatalf("unexpected no_verify res=%+v err=%v", res, err)
	}

	mode = "empty"
	res, _, err = client.QueryRefundVerifyContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223344")
	if err != nil || res.VerifyURL != "" || res.AuthToken != "" {
		t.Fatalf("unexpected empty res=%+v err=%v", res, err)
	}
}

// TestAgreeRefundContextSucceedsAndReturnsBusinessFailure 验证同意退款带令牌、空令牌成功以及业务拒绝场景。
func TestAgreeRefundContextSucceedsAndReturnsBusinessFailure(t *testing.T) {
	// seenAPI 和 seenData 记录模拟网关收到的接口名与请求载荷。
	var seenAPI, seenData string
	// server 模拟卖家同意退款 MTOP 网关，按请求体区分成功与需核身拒绝。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPI = r.URL.Query().Get("api")
		_ = r.ParseForm()
		seenData = r.PostForm.Get("data")
		w.Header().Set("Content-Type", "application/json")
		if seenData == `{"refundId":"90011223344","authToken":"tok-direct"}` || seenData == `{"refundId":"90011223345","authToken":""}` {
			_, _ = w.Write([]byte(`{"ret":["SUCCESS::调用成功"],"data":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":["FAIL_BIZ_NEED_VERIFY::需要支付宝核身"],"data":{}}`))
	}))
	defer server.Close()

	// client 是指向本地模拟同意退款网关的 MTOP 客户端。
	client := &ClientImpl{HTTPClient: server.Client(), AgreeRefundURL: server.URL + "/"}
	// ok、ret 和 err 保存同意退款请求执行结果与原始状态码。
	ok, ret, _, err := client.AgreeRefundContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223344", "tok-direct")
	if err != nil || !ok || seenAPI != "mtop.taobao.idle.merchant.refund.agree.refund" {
		t.Fatalf("AgreeRefundContext ok=%v ret=%v err=%v api=%q", ok, ret, err, seenAPI)
	}

	ok, ret, _, err = client.AgreeRefundContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223345", "")
	if err != nil || !ok {
		t.Fatalf("AgreeRefundContext empty authToken ok=%v ret=%v err=%v", ok, ret, err)
	}

	ok, _, _, err = client.AgreeRefundContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "900999", "")
	if ok || err == nil {
		t.Fatalf("expected business failure, got ok=%v err=%v", ok, err)
	}
}
