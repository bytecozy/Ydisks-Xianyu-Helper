package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	goofishapp "xianyu-go/internal/application/goofishitems"
	"xianyu-go/internal/xianyu/mtop"
)

// goofishClientStub 是货源台 MTOP 能力替身。
type goofishClientStub struct {
	mtop.Client
	publishErr   error
	downshelfErr error
	polishErr    error
	polishedOnce bool
	polishPaced  bool
	sawCookies   string
	lastPublish  mtop.GoofishPublishRequest
}

// GoofishEditDetail 记录传入 Cookie 并返回模拟商品编辑详情。
func (c *goofishClientStub) GoofishEditDetail(_ context.Context, cookies, itemID string, pace mtop.GoofishPaceFunc) (map[string]any, string, error) {
	c.sawCookies = cookies
	return map[string]any{"itemId": itemID}, "", pace(context.Background())
}

// GoofishPublishFromTemplate 记录发布入参并返回模拟新商品写结果。
func (c *goofishClientStub) GoofishPublishFromTemplate(_ context.Context, cookies string, req mtop.GoofishPublishRequest) (*mtop.GoofishWriteResult, error) {
	c.sawCookies = cookies
	c.lastPublish = req
	if c.publishErr != nil {
		return nil, c.publishErr
	}
	return &mtop.GoofishWriteResult{ItemID: "777", ItemURL: "https://www.goofish.com/item?id=777", Title: req.Title, Description: req.Title + "\n\n" + req.Description, PriceCents: req.PriceCents, Quantity: 1, CategoryID: "50025461", CategoryName: "游戏账号", ImageURL: "https://img/1.jpg"}, nil
}

// GoofishEditItem 返回模拟编辑后的商品写结果。
func (c *goofishClientStub) GoofishEditItem(_ context.Context, _ string, req mtop.GoofishEditRequest) (*mtop.GoofishWriteResult, error) {
	return &mtop.GoofishWriteResult{ItemID: req.ItemID, ItemURL: "u", Title: "新标题", Description: "新标题\n\n正文", PriceCents: 9900, Quantity: 1, CategoryID: "50025461"}, nil
}

// GoofishDownshelf 返回桩预设的下架错误或 nil。
func (c *goofishClientStub) GoofishDownshelf(context.Context, string, string, mtop.GoofishPaceFunc) error {
	return c.downshelfErr
}

// GoofishPolish 记录 Cookie 和节流调用并返回桩预设的擦亮状态。
func (c *goofishClientStub) GoofishPolish(_ context.Context, cookies, _ string, pace mtop.GoofishPaceFunc) (bool, error) {
	c.sawCookies = cookies
	c.polishPaced = pace != nil && pace(context.Background()) == nil
	return c.polishedOnce, c.polishErr
}

// GoofishOnSalePage 返回包含单件模拟在售商品的分页结果。
func (c *goofishClientStub) GoofishOnSalePage(context.Context, string, int, mtop.GoofishPaceFunc) (*mtop.GoofishOnSalePage, error) {
	return &mtop.GoofishOnSalePage{Items: []mtop.GoofishOnSaleItem{{ItemID: "1", Title: "a", Price: "1", Status: "on_sale"}}, HasMore: false}, nil
}

// newGoofishTestPort 构造注入测试数据库与零间隔节流器的货源台商品端口。
func newGoofishTestPort(t *testing.T, client *goofishClientStub) (*GoofishItemsPort, func()) {
	t.Helper()
	// store 和 cleanup 是隔离 SQLite 适配层测试库及其回收函数。
	store, cleanup := newAdapterTestStore(t)
	// publish 是货源台端口复用的单商品发布适配端口。
	publish := NewItemPublishPort(store, func() mtop.Client { return client }, nil, nil, nil)
	// port 是待测的货源台商品端口实例。
	port := NewGoofishItemsPort(publish)
	port.pacer = newGoofishPacer(0)
	return port, cleanup
}

// TestGoofishItemsPortPublishEditDownshelfSyncItemInfo 验证发布、编辑与下架会同步维护本地 item_info 且保留多规格开关。
func TestGoofishItemsPortPublishEditDownshelfSyncItemInfo(t *testing.T) {
	// client 是模拟成功响应的货源台 MTOP 替身。
	client := &goofishClientStub{}
	// port 和 cleanup 是装配完成的测试端口与资源清理函数。
	port, cleanup := newGoofishTestPort(t, client)
	defer cleanup()
	// ctx 是本次测试用例使用的背景上下文。
	ctx := context.Background()
	// result 和 err 保存按模板发布商品的返回摘要与错误。
	result, err := port.Publish(ctx, goofishapp.PublishInput{UserID: 1, CookieID: "cid", TemplateItemID: "100", Title: "标题", Description: "正文", PriceCents: 8850})
	if err != nil || result.ItemID != "777" || len(result.Warnings) != 0 {
		t.Fatalf("publish = %+v err=%v", result, err)
	}
	if client.sawCookies == "" {
		t.Fatal("没有把账号 Cookie 交给 MTOP")
	}
	// row 和 err 验证发布后本地 item_info 写入的标题、价格与类目。
	row, err := port.publish.store.Items.GetByCookieItem(ctx, "cid", "777")
	if err != nil || row.ItemTitle != "标题" || row.ItemPrice != "88.50" || row.ItemDescription != "标题\n\n正文" || row.ItemCategory != "50025461" {
		t.Fatalf("item_info = %+v err=%v", row, err)
	}
	// detail 解析本地商品详情 JSON 以校验状态和来源字段。
	var detail map[string]any
	_ = json.Unmarshal([]byte(row.ItemDetail), &detail)
	if detail["goofish_status"] != "on_sale" || detail["goofish_template_item_id"] != "100" || detail["item_image"] != "https://img/1.jpg" {
		t.Fatalf("detail = %#v", detail)
	}
	// err 保存手动开启多规格开关时的写库错误。
	if err := port.publish.store.Items.SetMultiSpec(ctx, "cid", "777", true); err != nil {
		t.Fatal(err)
	}

	// price 是编辑请求提交的新售价（单位分）。
	price := int64(9900)
	// err 验证编辑接口调用成功。
	if _, err := port.Edit(ctx, goofishapp.EditInput{UserID: 1, CookieID: "cid", ItemID: "777", PriceCents: &price}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	row, _ = port.publish.store.Items.GetByCookieItem(ctx, "cid", "777")
	_ = json.Unmarshal([]byte(row.ItemDetail), &detail)
	if row.ItemTitle != "新标题" || row.ItemPrice != "99.00" || !row.IsMultiSpec || detail["goofish_template_item_id"] != "100" {
		t.Fatalf("edit 后 item_info = %+v detail=%#v", row, detail)
	}

	// err 验证下架接口调用成功。
	if _, err := port.Downshelf(ctx, 1, "cid", "777"); err != nil {
		t.Fatalf("downshelf: %v", err)
	}
	row, _ = port.publish.store.Items.GetByCookieItem(ctx, "cid", "777")
	_ = json.Unmarshal([]byte(row.ItemDetail), &detail)
	if detail["goofish_status"] != "off_shelf" {
		t.Fatalf("downshelf 后 detail = %#v", detail)
	}
}

// TestGoofishItemsPortPublishWithStaticTemplatePayload 验证免模板静态载荷发布能正确透传并记录静态来源元数据。
func TestGoofishItemsPortPublishWithStaticTemplatePayload(t *testing.T) {
	// client 是记录发布请求的货源台 MTOP 替身。
	client := &goofishClientStub{}
	// port 和 cleanup 是装配完成的测试端口与资源清理函数。
	port, cleanup := newGoofishTestPort(t, client)
	defer cleanup()
	// ctx 是本次测试用例使用的背景上下文。
	ctx := context.Background()
	// payload 模拟外部传入的静态类目模板对象。
	payload := map[string]any{"itemCatDTO": map[string]any{"catId": "50023914", "channelCatId": "202032502"}}
	// result 和 err 保存静态模板发布的结果与错误。
	result, err := port.Publish(ctx, goofishapp.PublishInput{
		UserID: 1, CookieID: "cid", TemplatePayload: payload, Title: "静态模板标题", Description: "正文", PriceCents: 12000,
	})
	if err != nil || result.ItemID != "777" {
		t.Fatalf("publish = %+v err=%v", result, err)
	}
	if client.lastPublish.TemplateItemID != "" || client.lastPublish.TemplatePayload["itemCatDTO"] == nil {
		t.Fatalf("lastPublish = %+v", client.lastPublish)
	}
	// row 和 err 读取入库商品以核对模板来源标记。
	row, err := port.publish.store.Items.GetByCookieItem(ctx, "cid", "777")
	if err != nil {
		t.Fatalf("get item_info: %v", err)
	}
	// detail 解析商品详情 JSON 验证 static_payload 来源。
	var detail map[string]any
	_ = json.Unmarshal([]byte(row.ItemDetail), &detail)
	if detail["goofish_template_source"] != "static_payload" || detail["goofish_template_item_id"] != nil {
		t.Fatalf("detail = %#v", detail)
	}
}

// TestGoofishItemsPortErrorMapping 验证全部 MTOP 货源台错误类别能无损映射为应用层错误且不污染本地库。
func TestGoofishItemsPortErrorMapping(t *testing.T) {
	// cases 定义 MTOP 错误类别到应用层错误类别的期望映射表。
	cases := map[mtop.GoofishErrorKind]goofishapp.ErrorKind{
		mtop.GoofishErrInvalid:         goofishapp.KindInvalid,
		mtop.GoofishErrNotFound:        goofishapp.KindNotFound,
		mtop.GoofishErrSessionExpired:  goofishapp.KindAccountOffline,
		mtop.GoofishErrRisk:            goofishapp.KindRisk,
		mtop.GoofishErrRejected:        goofishapp.KindRejected,
		mtop.GoofishErrUncertain:       goofishapp.KindUncertain,
		mtop.GoofishErrAlreadyOffShelf: goofishapp.KindAlreadyOffShelf,
	}
	// from 和 want 依次验证每种错误类别的转换结果。
	for from, want := range cases {
		// client 注入指定类别的发布失败错误。
		client := &goofishClientStub{publishErr: &mtop.GoofishError{Kind: from, Message: "原文"}}
		// port 和 cleanup 为当前错误分支提供独立隔离数据库。
		port, cleanup := newGoofishTestPort(t, client)
		// err 保存发布返回的应用层映射错误。
		_, err := port.Publish(context.Background(), goofishapp.PublishInput{UserID: 1, CookieID: "cid", TemplateItemID: "1", Title: "t", PriceCents: 1})
		// appErr 用于解包校验映射后的错误类别与原文。
		var appErr *goofishapp.Error
		if !errors.As(err, &appErr) || appErr.Kind != want || appErr.Op != "publish" || appErr.Message != "原文" {
			t.Fatalf("%s → %#v", from, err)
		}
		// getErr 确认发布失败时未向本地 item_info 写入脏记录。
		if _, getErr := port.publish.store.Items.GetByCookieItem(context.Background(), "cid", "777"); getErr == nil {
			t.Fatalf("%s: 失败时不能写 item_info", from)
		}
		cleanup()
	}
}

// TestGoofishItemsPortRejectsForeignAccount 验证非账号所有者调用下架会被凭证校验拦截。
func TestGoofishItemsPortRejectsForeignAccount(t *testing.T) {
	// port 和 cleanup 构造隔离的测试端口。
	port, cleanup := newGoofishTestPort(t, &goofishClientStub{})
	defer cleanup()
	// err 保存跨用户调用下架返回的越权/不可用错误。
	_, err := port.Downshelf(context.Background(), 99, "cid", "1")
	// appErr 验证越权账号被归类为 KindAccountOffline。
	var appErr *goofishapp.Error
	if !errors.As(err, &appErr) || appErr.Kind != goofishapp.KindAccountOffline {
		t.Fatalf("err = %#v", err)
	}
}

// TestGoofishItemsPortAlreadyOffShelfStillMarksLocal 验证平台返回商品已下架时仍会把本地状态标记为 off_shelf。
func TestGoofishItemsPortAlreadyOffShelfStillMarksLocal(t *testing.T) {
	// client 模拟下架时平台反馈商品已经下架。
	client := &goofishClientStub{downshelfErr: &mtop.GoofishError{Kind: mtop.GoofishErrAlreadyOffShelf, Message: "已下架"}}
	// port 和 cleanup 构造隔离的测试端口。
	port, cleanup := newGoofishTestPort(t, client)
	defer cleanup()
	// err 确认先决发布步骤正常入库。
	if _, err := port.Publish(context.Background(), goofishapp.PublishInput{UserID: 1, CookieID: "cid", TemplateItemID: "1", Title: "t", PriceCents: 1}); err != nil {
		t.Fatal(err)
	}
	// err 保存平台返回的已下架错误。
	_, err := port.Downshelf(context.Background(), 1, "cid", "777")
	// appErr 校验返回的错误分类保持 KindAlreadyOffShelf。
	var appErr *goofishapp.Error
	if !errors.As(err, &appErr) || appErr.Kind != goofishapp.KindAlreadyOffShelf {
		t.Fatalf("err = %#v", err)
	}
	// row 读取本地商品记录确认状态已被刷新为 off_shelf。
	row, _ := port.publish.store.Items.GetByCookieItem(context.Background(), "cid", "777")
	// detail 解析商品详情 JSON 检查 goofish_status。
	var detail map[string]any
	_ = json.Unmarshal([]byte(row.ItemDetail), &detail)
	if detail["goofish_status"] != "off_shelf" {
		t.Fatalf("detail = %#v", detail)
	}
}

// TestGoofishPacerSpacesSameAccount 验证同账号串行限流间隔生效，不同账号互不阻塞且支持上下文取消。
func TestGoofishPacerSpacesSameAccount(t *testing.T) {
	// pacer 使用 50ms 间隔测试同账号节流排队行为。
	pacer := newGoofishPacer(50 * time.Millisecond)
	// ctx 是测试用的背景上下文。
	ctx := context.Background()
	// start 记录连续 3 次同账号节流前的起始时间。
	start := time.Now()
	// i 控制同账号连续预约 3 个时间槽。
	for i := 0; i < 3; i++ {
		// err 验证未取消上下文下的等待不返回错误。
		if err := pacer.forAccount("a")(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// elapsed 是同账号 3 次请求实际消耗的墙钟时间。
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("同账号 3 次请求只用了 %s，应至少间隔 2×50ms", elapsed)
	}
	start = time.Now()
	// err 验证另一账号 b 立即获得时间槽不受账号 a 影响。
	if err := pacer.forAccount("b")(ctx); err != nil || time.Since(start) > 20*time.Millisecond {
		t.Fatalf("不同账号不应互相等待: %v %s", err, time.Since(start))
	}
	// cancelled 和 cancel 构造已取消的上下文以验证节流立即退出。
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	// err 确认取消后的上下文立即返回取消错误。
	if err := pacer.forAccount("a")(cancelled); err == nil {
		t.Fatal("取消的上下文应返回错误")
	}
}

// TestGoofishItemsPortPolish 验证单件擦亮的正常成功、当日已擦亮幂等语义、错误映射及越权拦截。
func TestGoofishItemsPortPolish(t *testing.T) {
	// client 是模拟擦亮接口响应的 MTOP 替身。
	client := &goofishClientStub{}
	// port 和 cleanup 构造隔离的测试端口。
	port, cleanup := newGoofishTestPort(t, client)
	defer cleanup()
	// ctx 是测试用的背景上下文。
	ctx := context.Background()
	// result 和 err 保存首次擦亮的结果与错误。
	result, err := port.Polish(ctx, 1, "cid", "777")
	if err != nil || result.ItemID != "777" || result.AlreadyPolished || len(result.Warnings) != 0 {
		t.Fatalf("polish = %+v err=%v", result, err)
	}
	if client.sawCookies == "" || !client.polishPaced {
		t.Fatalf("没有把账号 Cookie 和节流器交给 MTOP: cookies=%q paced=%v", client.sawCookies, client.polishPaced)
	}
	client.polishedOnce = true
	result, err = port.Polish(ctx, 1, "cid", "777")
	if err != nil || !result.AlreadyPolished {
		t.Fatalf("already polished = %+v err=%v", result, err)
	}
	// getErr 确认擦亮操作不会向本地 item_info 写入记录。
	if _, getErr := port.publish.store.Items.GetByCookieItem(ctx, "cid", "777"); getErr == nil {
		t.Fatal("擦亮不应写 item_info")
	}

	client.polishedOnce = false
	// cases 定义擦亮场景下各类 MTOP 错误到应用层错误的期望映射。
	cases := map[mtop.GoofishErrorKind]goofishapp.ErrorKind{
		mtop.GoofishErrNotFound:       goofishapp.KindNotFound,
		mtop.GoofishErrSessionExpired: goofishapp.KindAccountOffline,
		mtop.GoofishErrRisk:           goofishapp.KindRisk,
		mtop.GoofishErrRejected:       goofishapp.KindRejected,
		mtop.GoofishErrUncertain:      goofishapp.KindUncertain,
	}
	// from 和 want 依次验证擦亮错误分类映射。
	for from, want := range cases {
		client.polishErr = &mtop.GoofishError{Kind: from, Message: "原文"}
		// err 保存擦亮返回的应用层错误。
		_, err := port.Polish(ctx, 1, "cid", "777")
		// appErr 校验映射后的错误类别、操作名与原文。
		var appErr *goofishapp.Error
		if !errors.As(err, &appErr) || appErr.Kind != want || appErr.Op != "polish" || appErr.Message != "原文" {
			t.Fatalf("%s → %#v", from, err)
		}
	}
	// err 验证其他用户调用擦亮会被账号归属校验拦截。
	if _, err := port.Polish(ctx, 99, "cid", "777"); err == nil {
		t.Fatal("别人的账号应该失败")
	}
}
