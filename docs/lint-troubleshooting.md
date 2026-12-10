# Go lint 包加载失败

`no go files to analyze` 不一定表示缺少 Go 源文件或需要 `go mod tidy`。
如果 `go list ./...` 正常、golangci-lint 却加载到 0 个包，先检查其子进程
是否能读写 Go 构建缓存。受限环境中的 `Access is denied` 可能被包加载器
掩盖为这条错误。全局临时目录不可写还可能被误报为已有 lint 进程运行。

`make lint` 和 `make lint-unused` 在 AirGate 工作区使用主仓库的 `.gocache`。
独立检出时，这两个目标沿用环境中的 `GOCACHE` 或 Go 的默认缓存路径。
golangci-lint 自己的缓存和锁仍位于 `airgate-core/.tools/`。

没有 Make 的 PowerShell 环境，可从 AirGate 主仓库根目录运行本地检查命令。

```powershell
.\script\use-shared-caches.ps1
Push-Location .\airgate-core\backend
try {
    go run ./cmd/local-lint
    if ($LASTEXITCODE -ne 0) { throw 'Go lint failed' }
} finally {
    Pop-Location
}
```

不要通过忽略退出码、禁用分析器或修改依赖来绕过包加载失败。
环境修复后必须重新执行完整 lint；格式化检查通过不代表静态分析通过。
