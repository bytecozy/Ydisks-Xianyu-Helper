package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestWaitForServiceRequiresHealthyResponse 封装TestWaitForServiceRequiresHealthy响应业务协调。
func TestWaitForServiceRequiresHealthyResponse(t *testing.T) {
	// server 用于本次流程后续判断的server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"degraded","database":"error"}`))
	}))
	t.Cleanup(server.Close)
	// originalURL 用于本次流程后续判断的originalURL
	originalURL := serviceURL
	serviceURL = server.URL
	t.Cleanup(func() { serviceURL = originalURL })

	// client 用于本次流程后续判断的client
	client := server.Client()
	if // err 用于本次流程后续判断的err
	err := waitForService(client, true, 20*time.Millisecond); err == nil {
		t.Fatal("degraded health response must not count as running")
	}
}

// TestWaitForServiceAcceptsHealthyResponse 封装TestWaitForServiceAcceptsHealthy响应业务协调。
func TestWaitForServiceAcceptsHealthyResponse(t *testing.T) {
	// server 用于本次流程后续判断的server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","database":"ok"}`))
	}))
	t.Cleanup(server.Close)
	// originalURL 用于本次流程后续判断的originalURL
	originalURL := serviceURL
	serviceURL = server.URL
	t.Cleanup(func() { serviceURL = originalURL })

	if // err 用于本次流程后续判断的err
	err := waitForService(server.Client(), true, time.Second); err != nil {
		t.Fatalf("healthy response should count as running: %v", err)
	}
}

// TestWaitForServiceDoesNotTreatUnhealthyResponseAsStopped 封装TestWaitForServiceDoesNotTreatUnhealthy响应AsStopped业务协调。
func TestWaitForServiceDoesNotTreatUnhealthyResponseAsStopped(t *testing.T) {
	// server 用于本次流程后续判断的server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	// originalURL 用于本次流程后续判断的originalURL
	originalURL := serviceURL
	serviceURL = server.URL
	t.Cleanup(func() { serviceURL = originalURL })

	if // err 用于本次流程后续判断的err
	err := waitForService(server.Client(), false, 20*time.Millisecond); err == nil {
		t.Fatal("reachable unhealthy service must not count as stopped")
	}
}

// TestWaitForServiceAcceptsUnreachableAsStopped 封装TestWaitForServiceAcceptsUnreachableAsStopped业务协调。
func TestWaitForServiceAcceptsUnreachableAsStopped(t *testing.T) {
	// server 用于本次流程后续判断的server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	// client 用于本次流程后续判断的client
	client := server.Client()
	// originalURL 用于本次流程后续判断的originalURL
	originalURL := serviceURL
	serviceURL = server.URL
	t.Cleanup(func() { serviceURL = originalURL })
	server.Close()

	if // err 用于本次流程后续判断的err
	err := waitForService(client, false, time.Second); err != nil {
		t.Fatalf("unreachable service should count as stopped: %v", err)
	}
}

// TestNewTrayHTTPClientBypassesEnvProxyForUnspecifiedAddress 验证托盘探测客户端绕过 0.0.0.0/:: 的环境变量代理。
func TestNewTrayHTTPClientBypassesEnvProxyForUnspecifiedAddress(t *testing.T) {
	// client 是托盘用于健康检查的默认客户端。
	client := newTrayHTTPClient()
	// transport、ok 取出底层传输配置以校验代理函数。
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatalf("托盘客户端应配置独立代理传输: %T", client.Transport)
	}
	// rawURL 表示应绕过代理的本机监听地址。
	for _, rawURL := range []string{"http://0.0.0.0:59188/health", "http://[::]:59188/health", "http://127.0.0.1:59188/health"} {
		// req、reqErr 保存健康检查请求对象与构造错误。
		req, reqErr := http.NewRequest(http.MethodGet, rawURL, nil)
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		// proxyURL、proxyErr 保存代理判定结果，本机地址必须直连。
		proxyURL, proxyErr := transport.Proxy(req)
		if proxyErr != nil || proxyURL != nil {
			t.Fatalf("托盘探测 %s 不应走代理: proxy=%v err=%v", rawURL, proxyURL, proxyErr)
		}
	}
}

// TestTrayOnlyConstructsHTTPClientViaFactory 验证 cmd/tray 生产代码仅通过 newTrayHTTPClient 构造 HTTP 客户端，防止遗漏代理绕过。
func TestTrayOnlyConstructsHTTPClientViaFactory(t *testing.T) {
	// fset 保存抽象语法树位置表，用于报告违规行号。
	fset := token.NewFileSet()
	// file、parseErr 解析 cmd/tray/main.go 源码用于静态检查。
	file, parseErr := parser.ParseFile(fset, "main.go", nil, 0)
	if parseErr != nil {
		t.Fatalf("解析 main.go 失败: %v", parseErr)
	}
	// factoryCount 统计 newTrayHTTPClient 内构造 http.Client 的次数，确保工厂函数本身存在且被识别。
	factoryCount := 0
	// decl 遍历顶层声明，定位每个函数体内的复合字面量。
	for _, decl := range file.Decls {
		// fn、ok 过滤函数声明。
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool { // node 是当前遍历到的语法树节点。
			// lit、isLit 检查节点是否为复合字面量。
			lit, isLit := node.(*ast.CompositeLit)
			if !isLit {
				return true
			}
			// sel、isSel 检查复合字面量类型是否为 http.Client。
			sel, isSel := lit.Type.(*ast.SelectorExpr)
			if !isSel {
				return true
			}
			// pkgIdent、isIdent 取出包名标识符。
			pkgIdent, isIdent := sel.X.(*ast.Ident)
			if !isIdent || pkgIdent.Name != "http" || sel.Sel.Name != "Client" {
				return true
			}
			if fn.Name.Name == "newTrayHTTPClient" {
				factoryCount++
				return true
			}
			t.Errorf("函数 %s（%s）直接构造了 http.Client，应改用 newTrayHTTPClient()", fn.Name.Name, fset.Position(lit.Pos()))
			return true
		})
	}
	if factoryCount != 1 {
		t.Fatalf("预期仅在 newTrayHTTPClient 中构造 1 次 http.Client，实际 %d 次", factoryCount)
	}
}
