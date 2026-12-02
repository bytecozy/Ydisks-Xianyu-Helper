package mtop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchRefundListPageContextParsesItemsAndButtons(t *testing.T) {
	var seenAPI, seenData, seenBiz string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPI = r.URL.Query().Get("api")
		seenBiz = r.Header.Get("idle_site_biz_code")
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

	client := &ClientImpl{HTTPClient: server.Client(), RefundListURL: server.URL + "/"}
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
	var payload map[string]any
	if err := json.Unmarshal([]byte(seenData), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["queryType"] != "refund" {
		t.Fatalf("queryType = %v", payload["queryType"])
	}
	if !page.NextPage || page.TotalCount != 2 || len(page.Items) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	item := page.Items[0]
	if item.RefundID != "90011223344" || item.OrderID != "5127907104039114743" || !item.CanAgree || item.ConsignTime != "" {
		t.Fatalf("unexpected item: %+v", item)
	}
}

func TestAgreeRefundContextSucceedsAndReturnsBusinessFailure(t *testing.T) {
	var seenAPI, seenData string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPI = r.URL.Query().Get("api")
		_ = r.ParseForm()
		seenData = r.PostForm.Get("data")
		w.Header().Set("Content-Type", "application/json")
		if seenData == `{"refundId":"90011223344"}` {
			_, _ = w.Write([]byte(`{"ret":["SUCCESS::调用成功"],"data":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":["FAIL_BIZ_NEED_VERIFY::需要支付宝核身"],"data":{}}`))
	}))
	defer server.Close()

	client := &ClientImpl{HTTPClient: server.Client(), AgreeRefundURL: server.URL + "/"}
	ok, ret, _, err := client.AgreeRefundContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "90011223344")
	if err != nil || !ok || seenAPI != "mtop.taobao.idle.merchant.refund.agree.refund" {
		t.Fatalf("AgreeRefundContext ok=%v ret=%v err=%v api=%q", ok, ret, err, seenAPI)
	}

	ok, _, _, err = client.AgreeRefundContext(context.Background(), "_m_h5_tk=tok123_999; unb=1001", "900999")
	if ok || err == nil {
		t.Fatalf("expected business failure, got ok=%v err=%v", ok, err)
	}
}
