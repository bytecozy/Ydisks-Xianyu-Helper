package ydcli

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

// TestNewHTTPClientBypassesEnvProxyForUnspecifiedAddress 验证 CLI 客户端在设置 HTTP_PROXY 且 NO_PROXY 不含 0.0.0.0 时，
// 仍可直连 0.0.0.0 管理地址，而远端地址继续遵循环境变量代理。
func TestNewHTTPClientBypassesEnvProxyForUnspecifiedAddress(t *testing.T) {
	if os.Getenv("XIANYU_YDCLI_PROXY_HELPER") == "1" {
		// targetPort 是父进程启动的本地管理接口监听端口。
		targetPort := os.Getenv("XIANYU_YDCLI_TARGET_PORT")
		// client 是被测 CLI 默认 HTTP 客户端。
		client := newHTTPClient()
		// body、sendErr 验证 CLI 请求 http://0.0.0.0:<port>/health 直连成功。
		body, sendErr := send(context.Background(), client, Config{URL: "http://" + net.JoinHostPort("0.0.0.0", targetPort)}, request{
			method: http.MethodGet,
			path:   "/health",
		})
		if sendErr != nil {
			t.Fatalf("CLI 请求 0.0.0.0 不应被 HTTP_PROXY 拦截: %v", sendErr)
		}
		if !strings.Contains(string(body), `"ok"`) {
			t.Fatalf("CLI 直连响应异常: %s", string(body))
		}
		// remoteResp、remoteErr 验证非本机地址在子进程内确实走测试代理。
		remoteResp, remoteErr := client.Get("http://ydcli-proxy-probe.invalid/health")
		if remoteErr != nil {
			t.Fatalf("CLI 远端探针应命中测试代理: %v", remoteErr)
		}
		_ = remoteResp.Body.Close()
		if remoteResp.StatusCode != http.StatusBadGateway {
			t.Fatalf("CLI 远端探针应收到测试代理 502，实际 %d", remoteResp.StatusCode)
		}
		return
	}

	// apiServer 模拟本机监听的管理 API。
	apiServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(apiServer.Close)
	// targetPort、splitErr 提取本地测试服务端口。
	_, targetPort, splitErr := net.SplitHostPort(strings.TrimPrefix(apiServer.URL, "http://"))
	if splitErr != nil {
		t.Fatal(splitErr)
	}
	// proxyHits 统计代理收到的总请求数。
	var proxyHits atomic.Int32
	// localHits 统计误发给代理的 0.0.0.0 请求数。
	var localHits atomic.Int32
	// proxyServer 模拟宿主机 HTTP_PROXY。
	proxyServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		proxyHits.Add(1)
		if strings.Contains(req.Host, "0.0.0.0") {
			localHits.Add(1)
		}
		writer.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxyServer.Close)

	// cmd 启动全新子进程执行辅助校验，避免受父进程 envProxyOnce 缓存影响。
	cmd := exec.Command(os.Args[0], "-test.run=^TestNewHTTPClientBypassesEnvProxyForUnspecifiedAddress$")
	// env 清理旧代理变量并注入不含 0.0.0.0 的 NO_PROXY。
	env := make([]string, 0, len(os.Environ())+8)
	// entry 是当前进程环境变量项。
	for _, entry := range os.Environ() {
		// upper 是大写前缀匹配用的环境变量文本。
		upper := strings.ToUpper(entry)
		if strings.HasPrefix(upper, "HTTP_PROXY=") || strings.HasPrefix(upper, "HTTPS_PROXY=") ||
			strings.HasPrefix(upper, "ALL_PROXY=") || strings.HasPrefix(upper, "NO_PROXY=") {
			continue
		}
		env = append(env, entry)
	}
	cmd.Env = append(env,
		"XIANYU_YDCLI_PROXY_HELPER=1",
		"XIANYU_YDCLI_TARGET_PORT="+targetPort,
		"HTTP_PROXY="+proxyServer.URL,
		"http_proxy="+proxyServer.URL,
		"NO_PROXY=localhost,127.0.0.1,::1",
		"no_proxy=localhost,127.0.0.1,::1",
	)
	// output、runErr 保存子进程输出与执行状态。
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("CLI 子进程代理回归测试失败: %v\n%s", runErr, string(output))
	}
	if localHits.Load() != 0 || proxyHits.Load() != 1 {
		t.Fatalf("代理命中计数异常: localHits=%d proxyHits=%d", localHits.Load(), proxyHits.Load())
	}
}
