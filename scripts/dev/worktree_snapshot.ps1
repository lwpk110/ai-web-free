param(
    [switch]$Force
)

$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$rootDir = [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $scriptDir)))

$commonDir = (& git -C $rootDir rev-parse --git-common-dir 2>$null)
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($commonDir)) {
    Write-Error "未检测到有效的 Git 仓库，无法定位主 worktree"
    exit 1
}

$commonTrim = $commonDir.Trim()
if (-not [System.IO.Path]::IsPathRooted($commonTrim)) {
    $commonTrim = Join-Path $rootDir $commonTrim
}
$commonFull = [System.IO.Path]::GetFullPath($commonTrim)
$mainWorktree = [System.IO.Path]::GetFullPath((Split-Path -Parent $commonFull))

if ($rootDir.TrimEnd('\', '/').Equals($mainWorktree.TrimEnd('\', '/'), [System.StringComparison]::OrdinalIgnoreCase)) {
    Write-Error "当前已位于主工作树 ($mainWorktree)，无需生成 worktree 离线快照"
    exit 1
}

$srcDb = Join-Path $mainWorktree "data\ai-web-free.db"
if (-not (Test-Path -LiteralPath $srcDb -PathType Leaf)) {
    Write-Error "主工作树不存在 SQLite 数据库: $srcDb"
    exit 1
}

$dstDataDir = Join-Path $rootDir "data"
$dstDb = Join-Path $dstDataDir "ai-web-free.db"
$dstEnv = Join-Path $rootDir ".env"

if ((Test-Path -LiteralPath $dstDb) -and (-not $Force)) {
    Write-Error "目标数据库已存在 ($dstDb)。如需覆盖，请传 -Force（或 make worktree-snapshot FORCE=1）"
    exit 1
}

New-Item -ItemType Directory -Path $dstDataDir -Force | Out-Null

foreach ($suffix in @("", "-wal", "-shm")) {
    $targetFile = $dstDb + $suffix
    if (Test-Path -LiteralPath $targetFile) {
        Remove-Item -LiteralPath $targetFile -Force
    }
    $sourceFile = $srcDb + $suffix
    if (Test-Path -LiteralPath $sourceFile -PathType Leaf) {
        Copy-Item -LiteralPath $sourceFile -Destination $targetFile -Force
    }
}

$safeKeys = @(
    "SERVER_HOST",
    "SERVER_PORT",
    "APP_PROFILE",
    "ADMIN_TOKEN",
    "GATEWAY_KEY_SECRET",
    "STREAM_MODE",
    "TOOL_CALLING_ENABLED"
)
$preserved = @{}
$srcEnv = Join-Path $mainWorktree ".env"
if (Test-Path -LiteralPath $srcEnv -PathType Leaf) {
    foreach ($line in (Get-Content -LiteralPath $srcEnv -Encoding UTF8)) {
        $trimmed = $line.Trim()
        if ([string]::IsNullOrWhiteSpace($trimmed) -or $trimmed.StartsWith("#")) { continue }
        $idx = $trimmed.IndexOf("=")
        if ($idx -le 0) { continue }
        $k = $trimmed.Substring(0, $idx).Trim()
        $v = $trimmed.Substring($idx + 1).Trim()
        if ($safeKeys -contains $k) {
            $preserved[$k] = $v
        }
    }
}

if (Test-Path -LiteralPath $dstEnv -PathType Leaf) {
    $bakPath = "$dstEnv.bak." + (Get-Date -Format "yyyyMMddHHmmss")
    Move-Item -LiteralPath $dstEnv -Destination $bakPath -Force
    Write-Host ">> [worktree-snapshot] 已备份原有 .env 至 $bakPath"
}

$lines = New-Object System.Collections.Generic.List[string]
$lines.Add("# 由 scripts/dev/worktree_snapshot.ps1 生成的本地离线隔离配置（安全屏蔽云端数据库与存储写凭证）")
$lines.Add("# 来源主工作树: $mainWorktree")
$lines.Add("")
foreach ($k in $safeKeys) {
    if ($preserved.ContainsKey($k)) {
        $lines.Add("$k=$($preserved[$k])")
    }
}
$lines.Add("")
$lines.Add("# 强制本地离线 SQLite，禁用云端同步与外网穿透")
$lines.Add("DATABASE_URL=data/ai-web-free.db")
$lines.Add("DB_MATERIALIZE_ENABLED=false")
$lines.Add("DB_LOCAL_PATH=data/ai-web-free.db")
$lines.Add("STORAGE_DIR=data/storage")
$lines.Add("QINIU_ACCESS_KEY=")
$lines.Add("QINIU_SECRET_KEY=")
$lines.Add("CF_TUNNEL_TOKEN=")
$lines.Add("CLASH_SUB_URL=")

$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllLines($dstEnv, $lines, $utf8NoBom)

Write-Host ">> [worktree-snapshot] 已拷贝离线 SQLite 快照至 $dstDb"
Write-Host ">> [worktree-snapshot] 已生成安全离线配置文件 $dstEnv（DataSource 将切换为 local，不会回退或写入云端）"
