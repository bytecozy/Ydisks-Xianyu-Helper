package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestBuildBrowserInstallIsolatedStableAcrossUnrelatedModuleChanges 验证主仓库 go.mod/go.sum
// 发生与 Playwright 无关的变动或新增测试文件时，隔离构建脚本生成的 Linux amd64 安装器二进制
// 字节摘要、权限与时间戳保持完全一致；仅当安装器源码本身变化时才改变摘要。
func TestBuildBrowserInstallIsolatedStableAcrossUnrelatedModuleChanges(t *testing.T) {
	// repoRoot 保存当前仓库根目录绝对路径，用于定位隔离构建脚本与源码文件。
	repoRoot := browserInstallRepoRoot(t)
	// scriptPath 保存 Dockerfile.debian13 与本测试共用的隔离构建脚本路径。
	scriptPath := filepath.Join(repoRoot, "scripts", "build-browser-install-isolated.sh")
	// shPath 保存宿主机 POSIX shell 路径；非类 Unix 宿主缺少 sh 时跳过脚本执行。
	shPath, shErr := exec.LookPath("sh")
	if shErr != nil {
		t.Skipf("当前宿主缺少 POSIX sh，跳过隔离构建脚本回归: %v", shErr)
	}

	// workRoot 保存本次回归的隔离临时根目录，测试结束由 testing 框架自动清理。
	workRoot := t.TempDir()
	// baselineDir 保存未修改的基线源码副本目录。
	baselineDir := filepath.Join(workRoot, "baseline")
	copyBrowserInstallBuildInputs(t, repoRoot, baselineDir)

	// unrelatedDir 保存模拟主仓库无关 go.mod/go.sum、测试文件变动及 git archive 时间戳偏移后的源码副本目录。
	unrelatedDir := filepath.Join(workRoot, "unrelated")
	copyBrowserInstallBuildInputs(t, repoRoot, unrelatedDir)
	mutateUnrelatedModuleFiles(t, unrelatedDir)
	shiftTreeModTimes(t, unrelatedDir, time.Date(2026, time.December, 29, 4, 3, 34, 0, time.UTC))

	// changedDir 保存修改了安装器主源码后的源码副本目录，用于确认真实改动会正常失效缓存。
	changedDir := filepath.Join(workRoot, "changed")
	copyBrowserInstallBuildInputs(t, repoRoot, changedDir)
	mutateBrowserInstallMain(t, changedDir)

	// baselineBin 保存基线源码构建出的安装器二进制路径。
	baselineBin := filepath.Join(workRoot, "out", "baseline-bin")
	// unrelatedBin 保存无关依赖变动后构建出的安装器二进制路径。
	unrelatedBin := filepath.Join(workRoot, "out", "unrelated-bin")
	// changedBin 保存安装器源码改动后构建出的安装器二进制路径。
	changedBin := filepath.Join(workRoot, "out", "changed-bin")

	runIsolatedBrowserInstallBuild(t, shPath, scriptPath, baselineDir, baselineBin)
	runIsolatedBrowserInstallBuild(t, shPath, scriptPath, unrelatedDir, unrelatedBin)
	runIsolatedBrowserInstallBuild(t, shPath, scriptPath, changedDir, changedBin)

	// baselineHash 保存基线二进制的 SHA-256 摘要；baselineInfo 保存其文件元数据。
	baselineHash, baselineInfo := readBinaryDigestAndInfo(t, baselineBin)
	// unrelatedHash 保存无关依赖变动后二进制的 SHA-256 摘要；unrelatedInfo 保存其文件元数据。
	unrelatedHash, unrelatedInfo := readBinaryDigestAndInfo(t, unrelatedBin)
	// changedHash 保存安装器源码改动后二进制的 SHA-256 摘要。
	changedHash, _ := readBinaryDigestAndInfo(t, changedBin)

	if baselineHash != unrelatedHash {
		t.Fatalf("主仓库无关 go.mod/go.sum/测试文件变动导致安装器二进制摘要漂移: baseline=%s unrelated=%s", baselineHash, unrelatedHash)
	}
	if baselineInfo.Size() != unrelatedInfo.Size() {
		t.Fatalf("无关变动后安装器二进制大小不一致: baseline=%d unrelated=%d", baselineInfo.Size(), unrelatedInfo.Size())
	}

	// wantModTime 保存隔离脚本约定的归一化 UTC 修改时间（2000-01-01T00:00:00Z）。
	wantModTime := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	if !baselineInfo.ModTime().UTC().Equal(wantModTime) || !unrelatedInfo.ModTime().UTC().Equal(wantModTime) {
		t.Fatalf("安装器二进制修改时间未归一化为 %s: baseline=%s unrelated=%s", wantModTime, baselineInfo.ModTime().UTC(), unrelatedInfo.ModTime().UTC())
	}
	if runtime.GOOS != "windows" && baselineInfo.Mode().Perm() != 0o755 {
		t.Fatalf("安装器二进制权限应为 0755，实际为 %o", baselineInfo.Mode().Perm())
	}
	if baselineHash == changedHash {
		t.Fatalf("修改 cmd/browser-install/main.go 后安装器二进制摘要未变化，缓存失效信号被吞掉: %s", changedHash)
	}
}

// TestDockerfileDebian13PreservesPlaywrightLayerCacheInvariants 验证 Dockerfile.debian13
// 维持 Playwright/Chromium 大层缓存稳定所需的全部结构不变量，防止后续上游合并意外回退。
func TestDockerfileDebian13PreservesPlaywrightLayerCacheInvariants(t *testing.T) {
	// repoRoot 保存当前仓库根目录绝对路径。
	repoRoot := browserInstallRepoRoot(t)
	// rawContent 保存 Dockerfile.debian13 原文字节；readErr 保存读取失败错误。
	rawContent, readErr := os.ReadFile(filepath.Join(repoRoot, "Dockerfile.debian13"))
	if readErr != nil {
		t.Fatalf("读取 Dockerfile.debian13 失败: %v", readErr)
	}

	// stages 保存按构建阶段名拆分后的 Dockerfile 片段。
	stages := splitDockerfileStages(string(rawContent))

	// builderStage 保存 browser-install-builder 阶段的指令正文；hasBuilder 标识是否找到该阶段。
	builderStage, hasBuilder := stages["browser-install-builder"]
	if !hasBuilder {
		t.Fatalf("Dockerfile.debian13 缺少 browser-install-builder 阶段")
	}
	if !strings.Contains(builderStage, "build-browser-install-isolated.sh") {
		t.Fatalf("browser-install-builder 必须通过 build-browser-install-isolated.sh 隔离编译")
	}
	if !strings.Contains(builderStage, "--mount=type=cache,target=/go/pkg/mod") || !strings.Contains(builderStage, "--mount=type=cache,target=/root/.cache/go-build") {
		t.Fatalf("browser-install-builder 必须启用 Go 模块与编译 BuildKit 缓存挂载")
	}
	if strings.Contains(builderStage, "go mod download") {
		t.Fatalf("browser-install-builder 不得执行全仓库 go mod download，避免无关依赖变动拖慢并击穿缓存")
	}

	// playwrightStage 保存 playwright-runtime 阶段的指令正文；hasPlaywright 标识是否找到该阶段。
	playwrightStage, hasPlaywright := stages["playwright-runtime"]
	if !hasPlaywright {
		t.Fatalf("Dockerfile.debian13 缺少 playwright-runtime 阶段")
	}
	if !strings.Contains(playwrightStage, "touch -h -t 200001010000") {
		t.Fatalf("playwright-runtime 必须归一化 /ms-playwright-go 与 /ms-playwright 文件时间戳")
	}

	// runtimeStage 保存最终 runtime 阶段的指令正文；hasRuntime 标识是否找到该阶段。
	runtimeStage, hasRuntime := stages["runtime"]
	if !hasRuntime {
		t.Fatalf("Dockerfile.debian13 缺少 runtime 阶段")
	}

	// driverCopyIdx 保存 Playwright driver 复制指令在 runtime 阶段中的偏移位置。
	driverCopyIdx := strings.Index(runtimeStage, "COPY --from=playwright-runtime /ms-playwright-go /ms-playwright-go")
	// browserCopyIdx 保存 Chromium 浏览器复制指令在 runtime 阶段中的偏移位置。
	browserCopyIdx := strings.Index(runtimeStage, "COPY --from=playwright-runtime /ms-playwright /ms-playwright")
	// depsRunIdx 保存 Chromium 系统依赖安装指令在 runtime 阶段中的偏移位置。
	depsRunIdx := strings.Index(runtimeStage, "install-deps chromium")
	// firstBackendIdx 保存 runtime 阶段第一条 COPY --from=backend 指令的偏移位置。
	firstBackendIdx := strings.Index(runtimeStage, "COPY --from=backend ")
	// dbseedIdx 保存 xianyu-dbseed 复制指令的偏移位置。
	dbseedIdx := strings.Index(runtimeStage, "COPY --from=backend /out/xianyu-dbseed /app/xianyu-dbseed")
	// dbverifyIdx 保存 xianyu-dbverify 复制指令的偏移位置。
	dbverifyIdx := strings.Index(runtimeStage, "COPY --from=backend /out/xianyu-dbverify /app/xianyu-dbverify")
	// serverIdx 保存高频变动的 xianyu-server 复制指令的偏移位置。
	serverIdx := strings.Index(runtimeStage, "COPY --from=backend /out/xianyu-server /app/xianyu-server")

	if driverCopyIdx < 0 || browserCopyIdx < 0 || depsRunIdx < 0 || firstBackendIdx < 0 {
		t.Fatalf("runtime 阶段缺少关键 Playwright 或后端二进制复制指令")
	}
	if driverCopyIdx >= firstBackendIdx || browserCopyIdx >= firstBackendIdx || depsRunIdx >= firstBackendIdx {
		t.Fatalf("runtime 阶段必须把全部 Playwright 与系统依赖大层放在 COPY --from=backend 之前")
	}
	if dbseedIdx < 0 || dbverifyIdx < 0 || serverIdx < 0 {
		t.Fatalf("runtime 阶段缺少 xianyu-dbseed、xianyu-dbverify 或 xianyu-server 复制指令")
	}
	if dbseedIdx >= serverIdx || dbverifyIdx >= serverIdx {
		t.Fatalf("runtime 阶段应将较稳定的 xianyu-dbseed/xianyu-dbverify 放在高频变动的 xianyu-server 之前")
	}

	// rawScript 保存隔离构建脚本原文字节；scriptReadErr 保存读取失败错误。
	rawScript, scriptReadErr := os.ReadFile(filepath.Join(repoRoot, "scripts", "build-browser-install-isolated.sh"))
	if scriptReadErr != nil {
		t.Fatalf("读取 build-browser-install-isolated.sh 失败: %v", scriptReadErr)
	}
	// scriptText 保存隔离构建脚本正文，用于守卫 CGO_ENABLED=0 与 LC_ALL=C 排序约束。
	scriptText := string(rawScript)
	if !strings.Contains(scriptText, "CGO_ENABLED=0 GOTOOLCHAIN=local go list -deps") {
		t.Fatalf("build-browser-install-isolated.sh 的 go list -deps 必须显式传入 CGO_ENABLED=0，与 go build 保持一致")
	}
	if !strings.Contains(scriptText, "LC_ALL=C sort -u") {
		t.Fatalf("build-browser-install-isolated.sh 必须使用 LC_ALL=C sort -u 保证跨区域依赖排序确定性")
	}
}

// browserInstallRepoRoot 返回当前仓库根目录绝对路径，供测试定位脚本与 Dockerfile。
func browserInstallRepoRoot(t *testing.T) string {
	t.Helper()
	// currentFile 保存本测试文件绝对路径；ok 标识 runtime.Caller 是否成功。
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("无法通过 runtime.Caller 定位测试文件路径")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", ".."))
}

// copyBrowserInstallBuildInputs 将隔离构建所需的 go.mod、go.sum 与 cmd/browser-install
// 复制到目标临时工作区 destDir，避免修改当前仓库工作树。
func copyBrowserInstallBuildInputs(t *testing.T, repoRoot, destDir string) {
	t.Helper()
	// mkdirErr 保存创建临时构建目录失败时的文件系统错误。
	if mkdirErr := os.MkdirAll(filepath.Join(destDir, "cmd", "browser-install"), 0o755); mkdirErr != nil {
		t.Fatalf("创建临时构建目录失败: %v", mkdirErr)
	}
	// rootFiles 保存需要复制到临时根目录的模块清单文件列表。
	rootFiles := []string{"go.mod", "go.sum"}
	// fileName 表示当前待复制的模块清单文件名。
	for _, fileName := range rootFiles {
		copySingleFile(t, filepath.Join(repoRoot, fileName), filepath.Join(destDir, fileName))
	}
	// entries 保存 cmd/browser-install 目录下的全部文件项；readErr 保存列目录错误。
	entries, readErr := os.ReadDir(filepath.Join(repoRoot, "cmd", "browser-install"))
	if readErr != nil {
		t.Fatalf("读取 cmd/browser-install 目录失败: %v", readErr)
	}
	// entry 表示当前遍历的目录项。
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		copySingleFile(
			t,
			filepath.Join(repoRoot, "cmd", "browser-install", entry.Name()),
			filepath.Join(destDir, "cmd", "browser-install", entry.Name()),
		)
	}
}

// copySingleFile 将 srcPath 的完整内容复制到 dstPath，并在出错时立即终止测试。
func copySingleFile(t *testing.T, srcPath, dstPath string) {
	t.Helper()
	// content 保存源文件字节内容；readErr 保存读文件错误。
	content, readErr := os.ReadFile(srcPath)
	if readErr != nil {
		t.Fatalf("读取文件 %s 失败: %v", srcPath, readErr)
	}
	// writeErr 保存写入目标临时文件失败时的文件系统错误。
	if writeErr := os.WriteFile(dstPath, content, 0o644); writeErr != nil {
		t.Fatalf("写入文件 %s 失败: %v", dstPath, writeErr)
	}
}

// mutateUnrelatedModuleFiles 在临时源码副本中模拟与 Playwright 无关的主仓库变动：
// 翻转 golang.org/x/text 的 indirect 注释、提升 go.mod 补丁号、向 go.sum 追加无关条目
// 以及其他版本残留记录，并在 cmd/browser-install 中新增一个测试文件。
func mutateUnrelatedModuleFiles(t *testing.T, srcDir string) {
	t.Helper()
	// goModPath 保存临时目录中的 go.mod 路径。
	goModPath := filepath.Join(srcDir, "go.mod")
	// rawGoMod 保存原始 go.mod 字节；readErr 保存读取错误。
	rawGoMod, readErr := os.ReadFile(goModPath)
	if readErr != nil {
		t.Fatalf("读取临时 go.mod 失败: %v", readErr)
	}
	// goModText 保存修改后的 go.mod 文本。
	goModText := string(rawGoMod)
	if strings.Contains(goModText, "golang.org/x/text v0.36.0 // indirect") {
		goModText = strings.Replace(goModText, "golang.org/x/text v0.36.0 // indirect", "golang.org/x/text v0.36.0", 1)
	} else if strings.Contains(goModText, "golang.org/x/text v0.36.0") {
		goModText = strings.Replace(goModText, "golang.org/x/text v0.36.0", "golang.org/x/text v0.36.0 // indirect", 1)
	} else {
		goModText += "\n// unrelated comment change\n"
	}
	// 降低补丁号（保持与当前 Go 工具链兼容）以模拟 go.mod 指令版本小幅变动。
	goModText = strings.Replace(goModText, "go 1.26.4", "go 1.26.0", 1)
	// goModWriteErr 保存写回修改后临时 go.mod 失败时的错误。
	if goModWriteErr := os.WriteFile(goModPath, []byte(goModText), 0o644); goModWriteErr != nil {
		t.Fatalf("写入临时 go.mod 失败: %v", goModWriteErr)
	}

	// goSumPath 保存临时目录中的 go.sum 路径。
	goSumPath := filepath.Join(srcDir, "go.sum")
	// rawGoSum 保存原始 go.sum 字节；sumReadErr 保存读取错误。
	rawGoSum, sumReadErr := os.ReadFile(goSumPath)
	if sumReadErr != nil {
		t.Fatalf("读取临时 go.sum 失败: %v", sumReadErr)
	}
	// mutatedGoSum 追加一条无关模块校验和与一条同路径不同版本的残留校验和，验证过滤逻辑精准匹配版本。
	mutatedGoSum := string(rawGoSum) +
		"example.com/unrelated/module v1.2.3 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n" +
		"github.com/go-stack/stack v1.8.0/go.mod h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=\n"
	// goSumWriteErr 保存写回修改后临时 go.sum 失败时的错误。
	if goSumWriteErr := os.WriteFile(goSumPath, []byte(mutatedGoSum), 0o644); goSumWriteErr != nil {
		t.Fatalf("写入临时 go.sum 失败: %v", goSumWriteErr)
	}

	// extraTestPath 保存模拟新增测试文件的路径，验证隔离构建不把测试文件打入缓存输入。
	extraTestPath := filepath.Join(srcDir, "cmd", "browser-install", "extra_cache_noise_test.go")
	// extraWriteErr 保存写入模拟测试噪声文件失败时的错误。
	if extraWriteErr := os.WriteFile(extraTestPath, []byte("package main\n\n// extraTestNoise 仅用于验证测试文件不污染安装器二进制。\nconst extraTestNoise = \"noise\"\n"), 0o644); extraWriteErr != nil {
		t.Fatalf("写入临时测试噪声文件失败: %v", extraWriteErr)
	}
}

// mutateBrowserInstallMain 修改临时副本中 cmd/browser-install/main.go 的一处参数说明文案，
// 用于验证安装器源码真正发生变化时，隔离构建产物的摘要会随之改变。
func mutateBrowserInstallMain(t *testing.T, srcDir string) {
	t.Helper()
	// mainPath 保存临时目录中的 main.go 路径。
	mainPath := filepath.Join(srcDir, "cmd", "browser-install", "main.go")
	// rawMain 保存原始 main.go 字节；readErr 保存读取错误。
	rawMain, readErr := os.ReadFile(mainPath)
	if readErr != nil {
		t.Fatalf("读取临时 main.go 失败: %v", readErr)
	}
	// updatedMain 替换一行命令行说明文本，确保不破坏语法且一定改变编译产物。
	updatedMain := strings.Replace(string(rawMain), "Playwright driver directory", "Playwright driver directory (mutated)", 1)
	if updatedMain == string(rawMain) {
		t.Fatalf("未在 cmd/browser-install/main.go 中找到预期的替换锚点")
	}
	// mainWriteErr 保存写回修改后临时 main.go 失败时的错误。
	if mainWriteErr := os.WriteFile(mainPath, []byte(updatedMain), 0o644); mainWriteErr != nil {
		t.Fatalf("写入临时 main.go 失败: %v", mainWriteErr)
	}
}

// shiftTreeModTimes 将目标目录下全部普通文件的访问与修改时间统一调整为 targetTime，
// 模拟每日发版 git archive 随新提交时间戳整体推进的场景。
func shiftTreeModTimes(t *testing.T, rootDir string, targetTime time.Time) {
	t.Helper()
	// walkErr 保存遍历目录并批量调整文件时间戳时的错误。
	walkErr := filepath.Walk(rootDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		return os.Chtimes(path, targetTime, targetTime)
	})
	if walkErr != nil {
		t.Fatalf("调整临时源码时间戳失败 (%s): %v", rootDir, walkErr)
	}
}

// runIsolatedBrowserInstallBuild 调用隔离构建脚本编译 Linux amd64 ELF 安装器二进制，
// 保证在不同宿主机系统上都能稳定验证字节级可重现性。
func runIsolatedBrowserInstallBuild(t *testing.T, shPath, scriptPath, srcDir, outputBin string) {
	t.Helper()
	// cmd 表示执行隔离构建脚本的子进程命令。
	cmd := exec.Command(shPath, scriptPath, srcDir, outputBin)
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local")
	// output 保存子进程合并标准输出与标准错误；runErr 保存执行失败错误。
	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("隔离构建脚本执行失败 (%s): %v\n%s", srcDir, runErr, string(output))
	}
}

// readBinaryDigestAndInfo 读取构建产物的 SHA-256 十六进制摘要与 os.FileInfo 元数据。
func readBinaryDigestAndInfo(t *testing.T, binPath string) (string, os.FileInfo) {
	t.Helper()
	// info 保存二进制文件的权限、大小与修改时间；statErr 保存 stat 失败错误。
	info, statErr := os.Stat(binPath)
	if statErr != nil {
		t.Fatalf("读取产物元数据失败 (%s): %v", binPath, statErr)
	}
	// content 保存二进制完整字节；readErr 保存读文件失败错误。
	content, readErr := os.ReadFile(binPath)
	if readErr != nil {
		t.Fatalf("读取产物字节失败 (%s): %v", binPath, readErr)
	}
	// digest 保存二进制内容的 SHA-256 校验和。
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:]), info
}

// splitDockerfileStages 将 Dockerfile 按 "FROM ... AS <name>" 拆分为阶段名到阶段正文片段的映射。
func splitDockerfileStages(content string) map[string]string {
	// stages 保存解析出的各构建阶段指令文本。
	stages := make(map[string]string)
	// currentStage 保存当前正在累积的阶段名。
	currentStage := ""
	// builder 保存当前阶段的指令文本缓冲区。
	var builder strings.Builder
	// flush 将当前缓冲区内容写入 stages 并重置缓冲区。
	flush := func() {
		if currentStage != "" {
			stages[currentStage] = builder.String()
		}
		builder.Reset()
	}

	// line 表示当前扫描的 Dockerfile 单行文本。
	for _, line := range strings.Split(content, "\n") {
		// trimmed 保存去除首尾空白后的行内容，用于识别 FROM 阶段头。
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(trimmed), "FROM ") {
			flush()
			currentStage = parseDockerfileStageAlias(trimmed)
		}
		if currentStage != "" {
			builder.WriteString(line)
			builder.WriteByte('\n')
		}
	}
	flush()
	return stages
}

// parseDockerfileStageAlias 从单行 FROM 指令中提取 AS 后面的构建阶段别名。
func parseDockerfileStageAlias(fromLine string) string {
	// fields 保存按空白拆分的 FROM 指令词元。
	fields := strings.Fields(fromLine)
	// idx 表示当前词元下标；field 表示当前词元文本。
	for idx, field := range fields {
		if strings.EqualFold(field, "AS") && idx+1 < len(fields) {
			return fields[idx+1]
		}
	}
	return ""
}
