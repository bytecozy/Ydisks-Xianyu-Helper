package adapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"xianyu-go/internal/engine"
	"xianyu-go/internal/renewal"
	xrenew "xianyu-go/internal/xianyu/renew"
)

// TestNewRuntimeBundle 验证生产运行时依赖在启动前一次性闭环装配，避免通过 setter 留下半成品。
func TestNewRuntimeBundle(t *testing.T) {
	// store、closeStore 是测试专用数据库及其资源释放函数。
	store, closeStore := newAdapterTestStore(t)
	defer closeStore()
	// bundle、err 是运行时闭环装配结果及其错误。
	bundle, err := NewRuntimeBundle(store, nil, nil, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatalf("NewRuntimeBundle error: %v", err)
	}
	if bundle == nil || bundle.Adapter == nil || bundle.Manager == nil || bundle.Notifier == nil || bundle.Automation == nil || bundle.Chat == nil || bundle.ChatApplication == nil {
		t.Fatalf("运行时依赖未完整装配: %+v", bundle)
	}
	if bundle.Adapter.chat != bundle.Chat || bundle.Adapter.automation != bundle.Automation || bundle.Adapter.notifier != bundle.Notifier || bundle.Adapter.markAuthExpired == nil {
		t.Fatal("Adapter 未持有构造期固定的运行时协作依赖")
	}
}

// TestNewRuntimeBundleRejectsNilStore 验证缺少必需数据库依赖时在构造期失败，而非启动后延迟失效。
func TestNewRuntimeBundleRejectsNilStore(t *testing.T) {
	// bundle、err 是缺少数据库时的装配结果及失败原因。
	bundle, err := NewRuntimeBundle(nil, nil, nil, nil)
	if err == nil || bundle != nil {
		t.Fatalf("缺少数据库应构造失败: bundle=%+v err=%v", bundle, err)
	}
}

// TestOnPasswordLoginRefreshMarksAuthExpiredOnRejectionAndSkipsTransientError 验证 MTOP 触发的协议续期在明确拒绝或长登录过期时立即标记 auth_expired，而瞬时网络错误不误标。
func TestOnPasswordLoginRefreshMarksAuthExpiredOnRejectionAndSkipsTransientError(t *testing.T) {
	// store、closeStore 是隔离数据库及清理函数。
	store, closeStore := newAdapterTestStore(t)
	defer closeStore()
	// ctx 是测试根上下文。
	ctx := context.Background()

	// closedServer 是已关闭的本地测试服务，用来构造稳定的瞬时传输错误。
	closedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	// closedURL 保存已关闭服务的地址。
	closedURL := closedServer.URL
	closedServer.Close()

	// validExp 保存未过期的长登录凭证时间戳，使续期流程进入网络请求阶段。
	validExp := strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)
	// saveErr 保存写入未过期长登录 Cookie 时的存储错误。
	if saveErr := store.Cookies.Save(ctx, "cid", "unb=1; havana_lgc_exp="+validExp, 1); saveErr != nil {
		t.Fatalf("写入未过期长登录 Cookie 失败: %v", saveErr)
	}

	// markedCalls 记录 markAuthExpired 回调收到的账号与原因。
	var markedCalls []string
	// adapterWithHook 保存挂接隔离冷却器和状态回调的适配器。
	adapterWithHook := New(store, nil, nil)
	adapterWithHook.cooldown = renewal.NewCooldownManager()
	adapterWithHook.markAuthExpired = func(cookieID, reason string) {
		markedCalls = append(markedCalls, cookieID+":"+reason)
	}
	adapterWithHook.SetRenewService(xrenew.Service{
		SilentHasLoginURL: closedURL,
		RetryDelay:        time.Millisecond,
		HTTPClient:        &http.Client{Timeout: time.Second},
	})
	if adapterWithHook.OnPasswordLoginRefresh(ctx, "cid") {
		t.Fatal("传输错误时协议续期应返回 false")
	}
	if len(markedCalls) != 0 {
		t.Fatalf("瞬时网络错误不应误标 auth_expired: %v", markedCalls)
	}

	// expiredExp 保存已过期的长登录凭证时间戳，命中 long_login_expired。
	expiredExp := strconv.FormatInt(time.Now().Add(-time.Hour).UnixMilli(), 10)
	// saveErr 保存写入过期长登录 Cookie 时的存储错误。
	if saveErr := store.Cookies.Save(ctx, "cid", "unb=1; havana_lgc_exp="+expiredExp, 1); saveErr != nil {
		t.Fatalf("写入过期长登录 Cookie 失败: %v", saveErr)
	}
	adapterWithHook.cooldown = renewal.NewCooldownManager()
	if adapterWithHook.OnPasswordLoginRefresh(ctx, "cid") {
		t.Fatal("长登录凭证过期时协议续期应返回 false")
	}
	if len(markedCalls) != 1 || markedCalls[0] != "cid:登录凭证已失效，自动续期失败，请重新扫码登录" {
		t.Fatalf("长登录凭证过期应立即触发 auth_expired 回调: %v", markedCalls)
	}

	// 进一步通过 NewRuntimeBundle 闭环验证：明确拒绝续期时通过 Manager.MarkAuthExpired 立即反映到运行状态。
	// disableErr 保存禁用测试账号时的存储错误；先禁用账号避免后台协程拨号外部网络。
	if disableErr := store.Cookies.SetStatus(ctx, "cid", false); disableErr != nil {
		t.Fatalf("禁用测试账号失败: %v", disableErr)
	}
	// saveErr 保存恢复未过期长登录 Cookie 时的存储错误。
	if saveErr := store.Cookies.Save(ctx, "cid", "unb=1; havana_lgc_exp="+validExp, 1); saveErr != nil {
		t.Fatalf("恢复未过期长登录 Cookie 失败: %v", saveErr)
	}
	// bundle、err 保存闭环运行时装配结果及其构造错误。
	bundle, err := NewRuntimeBundle(store, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewRuntimeBundle 失败: %v", err)
	}
	bundle.Adapter.cooldown = renewal.NewCooldownManager()
	// renewSvc、closeRenew 提供明确拒绝静默续期的模拟服务。
	renewSvc, closeRenew := unverifiedRenewService(t)
	defer closeRenew()
	bundle.Adapter.SetRenewService(renewSvc)
	// startErr 保存建立受管账号实例时的启动错误。
	if startErr := bundle.Manager.Start(ctx, "cid", "unb=1; havana_lgc_exp="+validExp); startErr != nil {
		t.Fatalf("启动受管账号失败: %v", startErr)
	}
	defer bundle.Manager.Stop("cid")
	if bundle.Manager.RecoverExpiredCredential(ctx, "cid") {
		t.Fatal("平台明确拒绝静默续期应返回 false")
	}
	// status 保存续期失败后 Manager 对外暴露的实时状态。
	status := bundle.Manager.RuntimeStatuses()["cid"]
	if status.State != engine.RuntimeAuthExpired || status.Connected {
		t.Fatalf("平台拒绝续期后运行状态应立即变为 auth_expired: %+v", status)
	}
}
