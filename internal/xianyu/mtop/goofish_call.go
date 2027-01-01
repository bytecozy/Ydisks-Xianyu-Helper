package mtop

// goofish fork：货源台接口的 MTOP 调用、Token 重签、风控识别与失败分类。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"time"

	"xianyu-go/internal/xianyu/protocol"
)

// goofishCall 发出一次（含 Token 过期重签）MTOP 调用并把失败分类。
// 只有 ret 为 SUCCESS 时返回 decoded；其余全部返回 *GoofishError。
func (c *ClientImpl) goofishCall(ctx context.Context, cookiesStr string, pace GoofishPaceFunc, spec goofishAPI, data any) (map[string]any, string, error) {
	// current 保存当前轮次用于签名与请求的明文 Cookie 字符串。
	current := goofishCurrentCookies(ctx, cookiesStr)
	// lastRet 记录最后一次令牌过期时平台返回的原始 ret 切片。
	var lastRet []string
	// attempt 最多尝试 3 轮，仅在网关报告令牌过期时重签重试。
	for attempt := 0; attempt < 3; attempt++ {
		if pace != nil {
			// err 保存按账号节流等待被取消或超时时的失败原因。
			if err := pace(ctx); err != nil {
				return nil, current, &GoofishError{Kind: GoofishErrUpstreamUnreachable, Stage: spec.stage, Message: spec.api + " 请求未发出：" + formatGoofishTransportErr(err), Err: err}
			}
		}
		// decoded 是单次调用解析后的 JSON 响应，updated 是平台回写的新 Cookie，err 是传输或解析错误。
		decoded, updated, err := c.goofishCallOnce(ctx, current, spec, data)
		// previous 记录本次调用前的 Cookie 快照，用于判断响应是否已自动轮换令牌。
		previous := current
		current = goofishPick(current, updated)
		// session 同步读取上下文共享会话中的最新合并 Cookie。
		if session := cookieSessionFromContext(ctx); session != nil {
			current, _, _ = session.State()
		}
		if err != nil {
			return nil, current, err
		}
		// ret 是平台响应中的业务状态码数组。
		ret := retFromDecoded(decoded)
		if hasMTopSuccess(ret) {
			return decoded, current, nil
		}
		if !isTokenExpiredRet(ret) {
			return nil, current, classifyGoofishRet(spec, ret)
		}
		// Token 过期：网关在业务之前拒绝，请求没有执行，可以安全重签后重试。
		lastRet = ret
		if attempt == 2 {
			break
		}
		if !mtopTokenCookieChanged(previous, current) {
			// refreshed 保存显式刷新令牌接口返回的新 Cookie，refreshErr 是刷新失败原因。
			refreshed, refreshErr := c.RefreshTokenContext(ctx, current)
			if refreshErr != nil {
				return nil, current, goofishRefreshError(spec, refreshErr)
			}
			current = refreshed.UpdatedCookies
		}
		// err 捕获重签重试退避期间上下文被取消的信号。
		if err := sleepCtx(ctx, MTopRetryGap); err != nil {
			return nil, current, &GoofishError{Kind: GoofishErrUpstreamUnreachable, Stage: spec.stage, Message: spec.api + " 请求未发出：" + formatGoofishTransportErr(err), Err: err}
		}
	}
	return nil, current, &GoofishError{Kind: GoofishErrRejected, Stage: spec.stage, Message: spec.api + " 登录令牌多次重签仍过期，请求未执行：" + formatMTopRet(lastRet), Ret: sanitizeMTopRet(lastRet)}
}

// goofishCallOnce 发一次请求。返回 decoded（ret 未判定）或已分类的传输/解析错误。
func (c *ClientImpl) goofishCallOnce(ctx context.Context, cookiesStr string, spec goofishAPI, data any) (map[string]any, string, error) {
	// rawData 保存序列化后的 MTOP data JSON 字节，err 是编码失败原因。
	rawData, err := json.Marshal(data)
	if err != nil {
		return nil, cookiesStr, goofishInvalid(spec.stage, "请求数据无法序列化："+err.Error())
	}
	// endpoint 是当前 MTOP 接口的完整 HTTPS 网关地址。
	endpoint := goofishH5Base + spec.api + "/" + spec.version + "/"
	// signingCookies 用于计算签名令牌，requestCookies 作为 HTTP Cookie 头发送。
	signingCookies, requestCookies := mtopRequestCookies(ctx, cookiesStr, "https://www.goofish.com/", endpoint)
	// t 是签名所需的毫秒级 Unix 时间戳文本。
	t := strconv.FormatInt(time.Now().UnixMilli(), 10)
	// sign 是按闲鱼 MTOP 协议生成的请求摘要签名。
	sign := protocol.GenerateSign(t, protocol.SignToken(signingCookies), string(rawData))
	// query 保存拼接后的标准 MTOP 查询参数串。
	query := buildMTopQuery(spec.api, spec.version, t, sign, spec.spmCnt, spec.spmPre, goofishLogID())
	// wrote 记录请求是否已完整写出；没写出的请求肯定没有到达闲鱼。
	wrote := false
	// traceCtx 挂载客户端网络追踪钩子，用于区分写请求未送达与送达后失联。
	traceCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			wrote = true
		}
	}})
	// req 是带追踪上下文与表单编码体的 HTTP POST 请求，err 是构造失败原因。
	req, err := http.NewRequestWithContext(traceCtx, http.MethodPost, endpoint+"?"+query, strings.NewReader("data="+url.QueryEscape(string(rawData))))
	if err != nil {
		return nil, cookiesStr, goofishInvalid(spec.stage, "无法构造请求："+err.Error())
	}
	setCommonHeaders(req, requestCookies)
	// timeout 为读接口分配 30 秒、写接口分配 60 秒单次网络超时。
	timeout := 30 * time.Second
	if spec.write {
		timeout = 60 * time.Second
	}
	// resp 是网关返回的原始 HTTP 响应，err 是连接或读取中断错误。
	resp, err := c.httpClientWithTimeout(timeout).Do(req)
	if err != nil {
		// cleanErr 是剥离签名查询串后的简洁传输错误描述。
		cleanErr := formatGoofishTransportErr(err)
		if !wrote || !spec.write {
			return nil, cookiesStr, &GoofishError{Kind: GoofishErrUpstreamUnreachable, Stage: spec.stage, Message: fmt.Sprintf("%s 请求失败（未送达闲鱼）：%s", spec.api, cleanErr), Err: err}
		}
		return nil, cookiesStr, &GoofishError{Kind: GoofishErrUncertain, Stage: spec.stage, Message: fmt.Sprintf("%s 请求已发出但没有收到结果：%s", spec.api, cleanErr), Err: err}
	}
	defer resp.Body.Close()
	// updated 是吸收响应 Set-Cookie 后的最新凭证字符串。
	updated := absorbMTopResponseCookies(ctx, cookiesStr, resp)
	// raw 是有上限读取的响应正文，readErr 是正文读取或解压失败原因。
	raw, readErr := readMTopBody(resp)
	if goofishLooksLikeRisk(resp, raw) {
		return nil, updated, &GoofishError{Kind: GoofishErrRisk, Stage: spec.stage, Message: spec.api + " 触发闲鱼风控验证（滑块/punish），未执行，请在闲鱼完成验证后再试", Ret: sanitizeMTopRet(goofishRetFromRaw(raw))}
	}
	if readErr != nil {
		return nil, updated, goofishTransportUncertain(spec, fmt.Sprintf("读取响应失败（HTTP %d）：%s", resp.StatusCode, sanitizeMTopText(readErr.Error())), readErr)
	}
	// decoded 保存反序列化后的 MTOP JSON 响应对象。
	var decoded map[string]any
	// err 保存响应体不是合法 JSON 时的解码失败原因。
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, updated, goofishTransportUncertain(spec, fmt.Sprintf("响应不是 JSON（HTTP %d）：%s", resp.StatusCode, truncate(sanitizeMTopText(string(raw)), 200)), err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		// ret 从非 2xx JSON 中提取状态码，以识别风控、会话过期或令牌过期。
		ret := retFromDecoded(decoded)
		if isRiskVerificationRet(ret) || isSessionExpiredRet(ret) || isTokenExpiredRet(ret) {
			return decoded, updated, nil
		}
		return nil, updated, goofishTransportUncertain(spec, fmt.Sprintf("HTTP %d：%s", resp.StatusCode, formatMTopRet(ret)), nil)
	}
	return decoded, updated, nil
}

// goofishTransportUncertain 写请求已送达但结果不明时归为 uncertain；读请求归为失败。
func goofishTransportUncertain(spec goofishAPI, detail string, cause error) error {
	if spec.write {
		return &GoofishError{Kind: GoofishErrUncertain, Stage: spec.stage, Message: spec.api + " 结果不明：" + detail, Err: cause}
	}
	return &GoofishError{Kind: GoofishErrRejected, Stage: spec.stage, Message: spec.api + " 失败：" + detail, Err: cause}
}

// goofishGatewayRejections 是网关在进入业务前就拒绝的 FAIL_SYS 码：请求肯定没有执行。
var goofishGatewayRejections = []string{"FAIL_SYS_API_NOT_FOUNDED", "FAIL_SYS_ILLEGAL_ACCESS", "FAIL_SYS_FLOWLIMIT", "FAIL_SYS_PARAMINVALID", "FAIL_SYS_ILLEGAL_ARGUMENT"}

// classifyGoofishRet 对非 SUCCESS、非 Token 过期的 ret 分类。
func classifyGoofishRet(spec goofishAPI, ret []string) error {
	// clean 是已脱敏的平台 ret 切片副本，text 是面向调用方的格式化 ret 摘要。
	clean := sanitizeMTopRet(ret)
	// text 保存供消息拼接使用的 ret 文本。
	text := formatMTopRet(ret)
	switch {
	case isRiskVerificationRet(ret):
		return &GoofishError{Kind: GoofishErrRisk, Stage: spec.stage, Message: spec.api + " 触发闲鱼风控验证，未执行：" + text, Ret: clean}
	case isSessionExpiredRet(ret):
		return &GoofishError{Kind: GoofishErrSessionExpired, Stage: spec.stage, Message: spec.api + " 登录已失效，请重新登录账号：" + text, Ret: clean}
	}
	// upper 是大写拼接后的 ret 文本，用于大小写无关匹配系统错误码。
	upper := strings.ToUpper(strings.Join(ret, " "))
	if len(ret) == 0 || strings.Contains(upper, "FAIL_SYS_") {
		// gateway 标记该系统错误是否属于肯定未进入业务逻辑的网关级拒绝。
		gateway := false
		// code 遍历已知的网关前置拒绝错误码列表。
		for _, code := range goofishGatewayRejections {
			if strings.Contains(upper, code) {
				gateway = true
				break
			}
		}
		if !gateway {
			if spec.write {
				return &GoofishError{Kind: GoofishErrUncertain, Stage: spec.stage, Message: spec.api + " 闲鱼系统错误，结果不明：" + firstNonEmpty(text, "ret 为空"), Ret: clean}
			}
			return &GoofishError{Kind: GoofishErrRejected, Stage: spec.stage, Message: spec.api + " 闲鱼系统错误：" + firstNonEmpty(text, "ret 为空"), Ret: clean}
		}
	}
	return &GoofishError{Kind: GoofishErrRejected, Stage: spec.stage, Message: "闲鱼拒绝：" + text, Ret: clean}
}

// goofishRefreshError 把 Token 刷新失败映射为风控、登录失效或未执行。
func goofishRefreshError(spec goofishAPI, err error) error {
	switch {
	case IsRiskVerificationErr(err):
		return &GoofishError{Kind: GoofishErrRisk, Stage: spec.stage, Message: spec.api + " 刷新登录令牌时触发风控，未执行：" + sanitizeMTopText(err.Error()), Err: err}
	case IsSessionExpiredErr(err):
		return &GoofishError{Kind: GoofishErrSessionExpired, Stage: spec.stage, Message: spec.api + " 登录已失效，请重新登录账号：" + sanitizeMTopText(err.Error()), Err: err}
	}
	return &GoofishError{Kind: GoofishErrRejected, Stage: spec.stage, Message: spec.api + " 登录令牌过期且刷新失败，未执行：" + sanitizeMTopText(err.Error()), Err: err}
}

// goofishRiskMarkers 是风控拦截页（滑块、punish）在响应体或跳转地址中的特征。
var goofishRiskMarkers = []string{"rgv587", "fail_sys_user_validate", "punish", "captcha", "x5secdata", "x5sec"}

// goofishLooksLikeRisk 判断响应是否为风控拦截页。
func goofishLooksLikeRisk(resp *http.Response, raw []byte) bool {
	if resp != nil && resp.Request != nil && resp.Request.URL != nil && containsAny(strings.ToLower(resp.Request.URL.String()), []string{"punish", "captcha"}) {
		return true
	}
	if len(raw) == 0 {
		return false
	}
	// probe 仅探测 JSON 顶层的 ret 数组，避免把业务字段内容误判为风控。
	var probe struct {
		Ret []string `json:"ret"`
	}
	if json.Unmarshal(raw, &probe) == nil {
		// 合法 JSON 只看 ret；data 里出现 captcha 等字样（如商品描述）不算风控。
		return isRiskVerificationRet(probe.Ret)
	}
	return containsAny(strings.ToLower(string(raw)), goofishRiskMarkers)
}

// goofishRetFromRaw 尝试从响应体取出 ret。
func goofishRetFromRaw(raw []byte) []string {
	// probe 解码响应体中可能存在的顶层 ret 数组。
	var probe struct {
		Ret []string `json:"ret"`
	}
	_ = json.Unmarshal(raw, &probe)
	return probe.Ret
}

// goofishUploadImages 按顺序上传图片；上传失败时写请求尚未发出，属于肯定没做成。
func (c *ClientImpl) goofishUploadImages(ctx context.Context, cookiesStr string, images []PublishImage, pace GoofishPaceFunc) ([]uploadedImage, string, error) {
	// current 跟踪上传图片过程中不断刷新的账号 Cookie。
	current := cookiesStr
	// out 按入参顺序收集每张图片上传成功后的图床元数据。
	out := make([]uploadedImage, 0, len(images))
	// i 是图片下标（从 0 起），img 是待上传的图片载荷。
	for i, img := range images {
		if pace != nil {
			// err 捕获每张图片上传前节流等待被中断的原因。
			if err := pace(ctx); err != nil {
				return nil, current, &GoofishError{Kind: GoofishErrUpstreamUnreachable, Stage: "upload", Message: "图片上传未开始：" + formatGoofishTransportErr(err), Err: err}
			}
		}
		// res 是单张图片上传返回的远程地址与尺寸，updated 是回写 Cookie，err 是上传失败原因。
		res, updated, err := c.uploadPublishImage(ctx, current, img)
		current = goofishPick(current, updated)
		if err != nil {
			// kind 区分业务拒收、瞬时传输故障与触发风控，message 给出可读的中文提示。
			kind := GoofishErrRejected
			// message 说明具体哪一张图片失败并明确未提交商品。
			message := fmt.Sprintf("第 %d 张图片上传失败，商品没有提交：%s", i+1, formatGoofishTransportErr(err))
			if IsRiskVerificationErr(err) {
				kind = GoofishErrRisk
				message = fmt.Sprintf("第 %d 张图片上传触发闲鱼风控，商品没有提交", i+1)
			} else if isGoofishTransportErr(err) {
				kind = GoofishErrUpstreamUnreachable
			}
			return nil, current, &GoofishError{Kind: kind, Stage: "upload", Message: message, Err: err}
		}
		out = append(out, res)
	}
	return out, current, nil
}

// goofishNotFoundMarkers 是闲鱼表示商品不存在/已删除/不属于本人的文案或错误码片段。
var goofishNotFoundMarkers = []string{"NOT_EXIST", "NOT_FOUND", "NOTEXIST", "ITEM_DELETED", "不存在", "已删除", "已被删除", "无权", "不是您的"}

// goofishOffShelfMarkers 是下架时商品本来就不在售的文案或错误码片段。
var goofishOffShelfMarkers = []string{"已下架", "已经下架", "下架状态", "非在售", "不在售", "OFF_SHELF", "ALREADY_DOWN", "ITEM_STATUS"}

// goofishNotFoundFromRejection 把业务拒绝中的「商品不存在」改判为 not_found。
func goofishNotFoundFromRejection(err error) error {
	// gerr 保存从错误链解包出的货源台 MTOP 错误。
	var gerr *GoofishError
	if errors.As(err, &gerr) && gerr.Kind == GoofishErrRejected && len(gerr.Ret) > 0 && containsAny(strings.Join(gerr.Ret, " "), goofishNotFoundMarkers) {
		// copied 克隆错误副本以避免原地修改原错误值。
		copied := *gerr
		copied.Kind = GoofishErrNotFound
		copied.Message = "商品不存在或不属于该账号：" + formatMTopRet(gerr.Ret)
		return &copied
	}
	return err
}

// goofishDownshelfRejection 区分下架时的「不存在」「本来就已下架」和其他拒绝。
func goofishDownshelfRejection(err error) error {
	// gerr 保存从错误链解包出的货源台 MTOP 错误。
	var gerr *GoofishError
	if !errors.As(err, &gerr) || gerr.Kind != GoofishErrRejected {
		return err
	}
	// text 合并 ret 与消息原文，统一匹配已下架或不存在特征词。
	text := strings.Join(append(append([]string{}, gerr.Ret...), gerr.Message), " ")
	switch {
	case containsAny(text, goofishOffShelfMarkers):
		// copied 是改判为已下架分类的错误副本。
		copied := *gerr
		copied.Kind = GoofishErrAlreadyOffShelf
		copied.Message = "商品本来就不在售（已下架或已售出）：" + firstNonEmpty(formatMTopRet(gerr.Ret), gerr.Message)
		return &copied
	case containsAny(text, goofishNotFoundMarkers):
		// copied 是改判为商品不存在分类的错误副本。
		copied := *gerr
		copied.Kind = GoofishErrNotFound
		copied.Message = "商品不存在或不属于该账号：" + firstNonEmpty(formatMTopRet(gerr.Ret), gerr.Message)
		return &copied
	}
	return err
}

// goofishTemplateError 模板读取失败一律算发布没做成（发布请求还没发）。
func goofishTemplateError(err error) error {
	// gerr 保存从错误链解包出的读取模板错误。
	var gerr *GoofishError
	if !errors.As(err, &gerr) {
		return &GoofishError{Kind: GoofishErrRejected, Stage: "edit_detail", Message: "读取模板商品失败，商品没有发布：" + err.Error(), Err: err}
	}
	// copied 克隆错误副本并调整为发布前阶段语义。
	copied := *gerr
	switch copied.Kind {
	case GoofishErrNotFound:
		copied.Kind = GoofishErrInvalid
		copied.Message = "模板商品不存在或不属于该账号：" + copied.Message
	case GoofishErrUncertain:
		copied.Kind = GoofishErrRejected
		copied.Message = "读取模板商品失败，商品没有发布：" + copied.Message
	case GoofishErrRejected, GoofishErrUpstreamUnreachable:
		copied.Message = "读取模板商品失败，商品没有发布：" + copied.Message
	}
	return &copied
}

// goofishStageError 编辑前的 editDetail 失败时编辑请求还没发，不可能是 uncertain。
func goofishStageError(err error, stage string) error {
	// gerr 保存从错误链解包出的编辑前拉取详情错误。
	var gerr *GoofishError
	if !errors.As(err, &gerr) {
		return &GoofishError{Kind: GoofishErrRejected, Stage: stage, Message: "读取商品详情失败，商品没有修改：" + err.Error(), Err: err}
	}
	// copied 克隆错误副本并将不确定错误收敛为明确未修改。
	copied := *gerr
	if copied.Kind == GoofishErrUncertain {
		copied.Kind = GoofishErrRejected
	}
	if copied.Kind == GoofishErrRejected || copied.Kind == GoofishErrUpstreamUnreachable {
		copied.Message = "读取商品详情失败，商品没有修改：" + copied.Message
	}
	return &copied
}

// isGoofishTransportErr 判断错误是否源于未完成送达的网络/超时/取消类传输故障。
func isGoofishTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	// netErr 判断是否属于底层网络错误（超时、断连、DNS 等）。
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	// urlErr 判断是否由 http.Client 传输层包装返回。
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// formatGoofishTransportErr 清洗传输错误文案并剥离 URL 查询参数（如 sign/t/log_id），便于告警与日志一眼可读。
func formatGoofishTransportErr(err error) string {
	if err == nil {
		return ""
	}
	// urlErr 提取底层 HTTP 请求 URL，保留路径并去掉查询参数与签名字段。
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil {
		// rawURL 保存脱敏后的请求地址。
		rawURL := urlErr.URL
		if parsed, parseErr := url.Parse(rawURL); parseErr == nil && parsed.Host != "" {
			parsed.RawQuery = ""
			parsed.Fragment = ""
			rawURL = parsed.String()
		}
		// cause 是传输层底层原因文本。
		cause := ""
		if urlErr.Err != nil {
			cause = urlErr.Err.Error()
		}
		if rawURL != "" && urlErr.Op != "" {
			return sanitizeMTopText(fmt.Sprintf("%s %q: %s", urlErr.Op, rawURL, cause))
		}
		if cause != "" {
			return sanitizeMTopText(cause)
		}
	}
	return sanitizeMTopText(err.Error())
}

// goofishCurrentCookies 优先使用上下文会话中的最新 Cookie。
func goofishCurrentCookies(ctx context.Context, fallback string) string {
	// session 读取上下文关联的账号 Cookie 会话快照。
	if session := cookieSessionFromContext(ctx); session != nil {
		// value 是会话当前持有的最新明文 Cookie。
		if value, _, _ := session.State(); value != "" {
			return value
		}
	}
	return fallback
}

// goofishPick 返回非空的新 Cookie。
func goofishPick(current, updated string) string {
	if strings.TrimSpace(updated) != "" {
		return updated
	}
	return current
}

// goofishInvalid 构造参数错误。
func goofishInvalid(stage, message string) error {
	return &GoofishError{Kind: GoofishErrInvalid, Stage: stage, Message: message}
}

// goofishItemURL 返回商品网页地址。
func goofishItemURL(itemID string) string {
	return "https://www.goofish.com/item?id=" + itemID
}

// goofishLogID 生成与网页版相同长度的 log_id。
func goofishLogID() string {
	// buf 存放 7 字节加密随机数以编码 14 位十六进制 log_id。
	buf := make([]byte, 7)
	// err 捕获系统随机源异常并退回到固定占位值。
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "goofish0000000"
	}
	return hex.EncodeToString(buf)
}

// firstNonEmpty 返回第一个非空字符串。
func firstNonEmpty(values ...string) string {
	// v 遍历候选文本，找到首个非空白字符串即返回。
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
