$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$rootDir = [System.IO.Path]::GetFullPath((Split-Path -Parent (Split-Path -Parent $scriptDir)))

function Test-IsReparsePoint([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return $false }
    $item = Get-Item -LiteralPath $Path -Force
    return (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
}

function Remove-JunctionSafely([string]$Path) {
    if (Test-IsReparsePoint $Path) {
        [System.IO.Directory]::Delete($Path, $false)
    }
}

function Invoke-WebNpmInstall([string]$WebDir, [string]$LockPath) {
    Push-Location $WebDir
    try {
        if (Test-Path -LiteralPath $LockPath -PathType Leaf) {
            Write-Host ">> [worktree-init] 执行 npm ci 安装前端依赖..."
            npm ci
        } else {
            Write-Host ">> [worktree-init] 执行 npm install 安装前端依赖..."
            npm install
        }
        if ($LASTEXITCODE -ne 0) {
            exit $LASTEXITCODE
        }
    } finally {
        Pop-Location
    }
}

$mainWorktree = ""
$commonDir = (& git -C $rootDir rev-parse --git-common-dir 2>$null)
if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($commonDir)) {
    $commonTrim = $commonDir.Trim()
    if (-not [System.IO.Path]::IsPathRooted($commonTrim)) {
        $commonTrim = Join-Path $rootDir $commonTrim
    }
    $commonFull = [System.IO.Path]::GetFullPath($commonTrim)
    $candidateMain = Split-Path -Parent $commonFull
    if (Test-Path -LiteralPath $candidateMain -PathType Container) {
        $mainWorktree = $candidateMain.TrimEnd('\', '/')
    }
}

$rootTrimmed = $rootDir.TrimEnd('\', '/')
$isWorktree = (-not [string]::IsNullOrWhiteSpace($mainWorktree)) -and (-not $rootTrimmed.Equals($mainWorktree, [System.StringComparison]::OrdinalIgnoreCase))

$dataMode = "local (当前目录)"
if ($env:AI_WEB_FREE_ISOLATED -match '^(?i:true|1|yes)$') {
    $dataMode = "isolated (纯净独立沙盒，不读取主仓 .env/data)"
} elseif (-not [string]::IsNullOrWhiteSpace($env:AI_WEB_FREE_HOME)) {
    $dataMode = "env_home ($($env:AI_WEB_FREE_HOME))"
} elseif ($isWorktree) {
    if (Test-Path -LiteralPath (Join-Path $rootDir ".env") -PathType Leaf) {
        $dataMode = "local (当前 worktree 存在独立 .env)"
    } elseif (
        (Test-Path -LiteralPath (Join-Path $mainWorktree ".env") -PathType Leaf) -or
        (Test-Path -LiteralPath (Join-Path $mainWorktree "data\ai-web-free.db") -PathType Leaf) -or
        (Test-Path -LiteralPath (Join-Path $mainWorktree "data\storage") -PathType Container)
    ) {
        $dataMode = "worktree_fallback (自动复用主工作树: $mainWorktree)"
    }
}

Write-Host ">> [worktree-init] WorkDir     : $rootDir"
if ($isWorktree) {
    Write-Host ">> [worktree-init] MainWorktree: $mainWorktree"
}
Write-Host ">> [worktree-init] DataMode    : $dataMode"

$webDir = Join-Path $rootDir "web"
$nmPath = Join-Path $webDir "node_modules"
$lockPath = Join-Path $webDir "package-lock.json"
$hashMarker = Join-Path $webDir ".worktree-node-modules.lockhash"

if ($isWorktree) {
    $mainWebDir = Join-Path $mainWorktree "web"
    $mainNmPath = Join-Path $mainWebDir "node_modules"
    $mainLockPath = Join-Path $mainWebDir "package-lock.json"

    if ((Test-Path -LiteralPath $mainNmPath -PathType Container) -and (Test-Path -LiteralPath $lockPath -PathType Leaf) -and (Test-Path -LiteralPath $mainLockPath -PathType Leaf)) {
        $curHash = (Get-FileHash -LiteralPath $lockPath -Algorithm SHA256).Hash.ToLowerInvariant()
        $mainHash = (Get-FileHash -LiteralPath $mainLockPath -Algorithm SHA256).Hash.ToLowerInvariant()

        if ($curHash -eq $mainHash) {
            if (-not (Test-Path -LiteralPath $nmPath)) {
                New-Item -ItemType Junction -Path $nmPath -Target $mainNmPath | Out-Null
                Set-Content -LiteralPath $hashMarker -Value $curHash -Encoding UTF8
                Write-Host ">> [worktree-init] package-lock.json 哈希一致 ($($curHash.Substring(0, 12)))，已创建跨盘 Junction 复用主工作树 web/node_modules"
            } elseif (Test-IsReparsePoint $nmPath) {
                Set-Content -LiteralPath $hashMarker -Value $curHash -Encoding UTF8
                Write-Host ">> [worktree-init] 复用现有 web/node_modules Junction（lock 哈希一致: $($curHash.Substring(0, 12))）"
            } else {
                Write-Host ">> [worktree-init] 当前 worktree 已存在独立 web/node_modules，保持原样"
            }
            exit 0
        }

        Write-Host ">> [worktree-init] 检测到 package-lock.json 哈希不一致，切换为当前 worktree 独立安装"
        if (Test-IsReparsePoint $nmPath) {
            Remove-JunctionSafely $nmPath
        }
        if (Test-Path -LiteralPath $hashMarker) {
            Remove-Item -LiteralPath $hashMarker -Force -ErrorAction SilentlyContinue
        }
        if (-not (Test-Path -LiteralPath $nmPath)) {
            Invoke-WebNpmInstall $webDir $lockPath
        }
        exit 0
    }
}

if (-not (Test-Path -LiteralPath $nmPath)) {
    Invoke-WebNpmInstall $webDir $lockPath
} else {
    Write-Host ">> [worktree-init] web/node_modules 已就绪"
}
