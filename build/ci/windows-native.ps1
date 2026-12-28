<#
.SYNOPSIS
原生 Windows 无屏产品测试与完整静态检查（go test + go vet），供 build.yml 与 ci-test.yml 共用。

.DESCRIPTION
1. 校验原生 Windows Go 工具链（GOHOSTOS/GOHOSTARCH 与 Go >= go1.27.5，以及可选 DISPLAYKVM_GO_VERSION）；
2. 动态解析 desktop/go.mod 锁定外部模块并预取至 desktop/.cache/gomod，随后关闭 GOPROXY/GOSUMDB 离线测试；
3. 在当前账户 LocalAppData 下独占创建 GUID 临时根目录并核验路径与所有者安全边界，避免 runner 默认 TEMP 祖先权限干扰 settingslock 测试；
4. 执行根模块与 desktop 模块的 go test 与完整 go vet（启用完整 unsafeptr 校验），失败时输出脱敏截断的 GitHub Actions 注释并将存在的日志流式脱敏落盘至 RunnerTemp，在 finally 中安全还原环境变量与清理空目录。
#>
[CmdletBinding()]
param(
  [Parameter()]
  [ValidateSet('amd64', 'arm64')]
  [string] $BuildArch = $env:BUILD_ARCH,

  [Parameter()]
  [string] $Workspace = $env:GITHUB_WORKSPACE,

  [Parameter()]
  [string] $RunnerTemp = $env:RUNNER_TEMP,

  [Parameter()]
  [string] $ExpectedGoVersion = $env:DISPLAYKVM_GO_VERSION
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if (-not $BuildArch) {
  throw '必须通过 -BuildArch 或 BUILD_ARCH 环境变量指定目标架构（amd64 或 arm64）'
}
if (-not $Workspace) {
  $Workspace = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
}
if (-not $RunnerTemp) {
  $RunnerTemp = [IO.Path]::GetTempPath()
}

function Resolve-DesktopModules {
  param(
    [Parameter(Mandatory)]
    [string] $GoModPath
  )

  if (-not (Test-Path -LiteralPath $GoModPath -PathType Leaf)) {
    throw "找不到 desktop 模块文件：$GoModPath"
  }

  $rawJson = go mod edit -json $GoModPath
  if ($LASTEXITCODE -ne 0) {
    throw 'go mod edit -json 解析 desktop/go.mod 失败'
  }

  $modInfo = ($rawJson -join "`n") | ConvertFrom-Json
  $localReplaces = @{}
  $remoteReplaces = @{}

  if ($null -ne $modInfo.PSObject.Properties['Replace'] -and $null -ne $modInfo.Replace) {
    foreach ($rep in @($modInfo.Replace)) {
      if ($null -eq $rep -or $null -eq $rep.Old -or -not $rep.Old.Path) {
        continue
      }
      $newVer = if ($null -ne $rep.New -and $null -ne $rep.New.PSObject.Properties['Version']) {
        [string] $rep.New.Version
      } else {
        ''
      }
      if (-not $newVer) {
        $localReplaces[$rep.Old.Path] = $true
      } elseif ($rep.New.Path) {
        $remoteReplaces[$rep.Old.Path] = "$($rep.New.Path)@$newVer"
      }
    }
  }

  $seen = @{}
  $resolved = [Collections.Generic.List[string]]::new()
  if ($null -ne $modInfo.PSObject.Properties['Require'] -and $null -ne $modInfo.Require) {
    foreach ($req in @($modInfo.Require)) {
      if ($null -eq $req -or -not $req.Path -or -not $req.Version) {
        continue
      }
      if ($localReplaces.ContainsKey($req.Path)) {
        continue
      }
      $entry = if ($remoteReplaces.ContainsKey($req.Path)) {
        $remoteReplaces[$req.Path]
      } else {
        "$($req.Path)@$($req.Version)"
      }
      if (-not $seen.ContainsKey($entry)) {
        $seen[$entry] = $true
        $resolved.Add($entry)
      }
    }
  }

  if ($resolved.Count -eq 0) {
    throw "未从 $GoModPath 解析到任何外部依赖模块"
  }
  return $resolved.ToArray()
}

function Write-TestFailureAnnotation {
  param(
    [Parameter(Mandatory)]
    [string] $Phase,

    [Parameter(Mandatory)]
    [string] $LogPath,

    [Parameter(Mandatory)]
    [int] $TestExitCode
  )

  # 普通日志可能无法匿名读取；只从本次测试输出提取错误，不打印环境或凭据。
  # 在脱敏前先对超长行截断并保护代理对，避免正则处理极端输入；
  # 保留首个错误及上下文、失败摘要（上限 256 行）与末尾六行，在转义后严格控制在 < 8192 UTF-8 字节内。
  $resolvedLogPath = (Resolve-Path -LiteralPath $LogPath).ProviderPath
  $firstError = [Collections.Generic.List[string]]::new()
  $failedSummary = [Collections.Generic.List[string]]::new()
  $totalSummaryLines = 0
  $needSummaryDetail = $false
  $tail = [Collections.Generic.Queue[string]]::new()
  $pemBeginRegex = '(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $pemEndRegex = '(?i)-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $pemSingleLineRegex = '(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----.*-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $inPemPrivateKey = $false
  foreach ($line in [IO.File]::ReadLines($resolvedLogPath)) {
    $rawLine = $line
    if ($rawLine.Length -gt 16384) {
      $cutLen = 16384
      if ([char]::IsHighSurrogate($rawLine[$cutLen - 1])) { $cutLen = 16383 }
      $rawLine = $rawLine.Substring(0, $cutLen)
    }
    # 跨行 PEM 私钥块 Fail-Closed：命中 BEGIN 仅输出占位符，未同行闭合则吞掉后续行直至 END 或 EOF。
    if ($inPemPrivateKey) {
      if ([regex]::IsMatch($rawLine, $pemEndRegex)) {
        $inPemPrivateKey = $false
      }
      continue
    }
    if ([regex]::IsMatch($rawLine, $pemBeginRegex)) {
      if (-not [regex]::IsMatch($rawLine, $pemSingleLineRegex)) {
        $inPemPrivateKey = $true
      }
      $excerpt = '<redacted-private-key>'
      if ($tail.Count -eq 6) { $null = $tail.Dequeue() }
      $tail.Enqueue($excerpt)
      if ($firstError.Count -gt 0 -and $firstError.Count -lt 8) {
        $firstError.Add($excerpt)
      }
      continue
    }
    $excerpt = ConvertTo-RedactedDiagnosticLine -Line $rawLine
    if ($excerpt.Length -gt 160) {
      $cut = 157
      if ([char]::IsHighSurrogate($excerpt[$cut - 1])) { $cut = 156 }
      $excerpt = $excerpt.Substring(0, $cut) + '...'
    }
    if ($tail.Count -eq 6) { $null = $tail.Dequeue() }
    $tail.Enqueue($excerpt)
    if (($firstError.Count -gt 0 -and $firstError.Count -lt 8) -or
        ($firstError.Count -eq 0 -and $rawLine -match '(^panic:|^fatal error:|^\s*--- FAIL:|^FAIL(?:\s|$)|^#\s|:\d+(?::\d+)?:\s)')) {
      $firstError.Add($excerpt)
    }
    # 摘要状态机基于脱敏前原始行判定，防止 <redacted-path> 或边界误采污染后续断言。
    if ($rawLine -match '^FAIL\t') {
      $totalSummaryLines++
      if ($failedSummary.Count -lt 256) { $failedSummary.Add($excerpt) }
      $needSummaryDetail = $false
    } elseif ($rawLine -match '^(?:\s*--- FAIL:|panic:|fatal error:|#\s)') {
      $totalSummaryLines++
      if ($failedSummary.Count -lt 256) { $failedSummary.Add($excerpt) }
      $needSummaryDetail = $true
    } elseif ($rawLine -cmatch '^(?:FAIL$|\s*--- (?:PASS|SKIP):|ok\s+|\?\s+|=== )') {
      $needSummaryDetail = $false
    } elseif ($needSummaryDetail -and $rawLine -match '(?::\d+(?::\d+)?:\s|\.go:\d+(?:\s|$))') {
      $totalSummaryLines++
      if ($failedSummary.Count -lt 256) { $failedSummary.Add($excerpt) }
      $needSummaryDetail = $false
    }
  }
  $maxBytes = 8191
  $prefix = "::error title=Windows $Phase go test::"
  $headerEsc = ("$Phase go test exit code $TestExitCode").Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
  $firstHeaderEsc = ("`n首个错误及上下文：`n").Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
  $summaryHeaderEsc = ("`n失败摘要：`n").Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
  $tailHeaderEsc = ("`n末尾（至多六行）：`n").Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
  $nlEsc = '%0A'
  $nlEscBytes = 3
  $prefixBytes = [Text.Encoding]::UTF8.GetByteCount($prefix)
  $baseBytes = $prefixBytes + [Text.Encoding]::UTF8.GetByteCount($headerEsc)
  $truncNoteWorst = "...（共 $totalSummaryLines 行失败摘要，已显示前 $totalSummaryLines 行，完整日志见当前步骤日志）"
  $truncNoteWorstBytes = $nlEscBytes + [Text.Encoding]::UTF8.GetByteCount($truncNoteWorst.Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A'))

  $tailArray = $tail.ToArray()
  $tailEscList = [Collections.Generic.List[string]]::new()
  $tailBytes = 0
  if ($tailArray.Count -gt 0) {
    $tailBytes = [Text.Encoding]::UTF8.GetByteCount($tailHeaderEsc)
    for ($i = 0; $i -lt $tailArray.Count; $i++) {
      $lineEsc = $tailArray[$i].Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
      $sepBytes = if ($i -gt 0) { $nlEscBytes } else { 0 }
      $tailEscList.Add($lineEsc)
      $tailBytes += $sepBytes + [Text.Encoding]::UTF8.GetByteCount($lineEsc)
    }
  }

  $firstEscList = [Collections.Generic.List[string]]::new()
  $firstBytes = 0
  if ($firstError.Count -gt 0) {
    $firstHeaderBytes = [Text.Encoding]::UTF8.GetByteCount($firstHeaderEsc)
    $reserveForSummary = if ($totalSummaryLines -gt 0) {
      [Text.Encoding]::UTF8.GetByteCount($summaryHeaderEsc) + $truncNoteWorstBytes
    } else {
      0
    }
    $firstBudget = $maxBytes - $baseBytes - $tailBytes - $reserveForSummary
    $usedFirst = 0
    for ($i = 0; $i -lt $firstError.Count; $i++) {
      $lineEsc = $firstError[$i].Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
      $sepBytes = if ($firstEscList.Count -gt 0) { $nlEscBytes } else { 0 }
      $addBytes = $sepBytes + [Text.Encoding]::UTF8.GetByteCount($lineEsc)
      if ($firstEscList.Count -eq 0 -or ($firstHeaderBytes + $usedFirst + $addBytes) -le $firstBudget) {
        if (($baseBytes + $tailBytes + $firstHeaderBytes + $usedFirst + $addBytes) -le $maxBytes) {
          $firstEscList.Add($lineEsc)
          $usedFirst += $addBytes
        } else {
          break
        }
      } else {
        break
      }
    }
    if ($firstEscList.Count -gt 0) {
      $firstBytes = $firstHeaderBytes + $usedFirst
    }
  }

  $shown = [Collections.Generic.List[string]]::new()
  $shownEscBytes = 0
  if ($totalSummaryLines -gt 0) {
    $summaryHeaderBytes = [Text.Encoding]::UTF8.GetByteCount($summaryHeaderEsc)
    $remainingBudget = $maxBytes - $baseBytes - $firstBytes - $tailBytes - $summaryHeaderBytes
    for ($i = 0; $i -lt $failedSummary.Count; $i++) {
      $itemEsc = $failedSummary[$i].Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
      $sepBytes = if ($shown.Count -gt 0) { $nlEscBytes } else { 0 }
      $itemBytes = $sepBytes + [Text.Encoding]::UTF8.GetByteCount($itemEsc)
      $needTruncBytes = if (($shown.Count + 1) -lt $totalSummaryLines) { $truncNoteWorstBytes } else { 0 }
      if (($shownEscBytes + $itemBytes + $needTruncBytes) -le $remainingBudget) {
        $shown.Add($itemEsc)
        $shownEscBytes += $itemBytes
      } else {
        break
      }
    }
  }

  $summaryParts = [Collections.Generic.List[string]]::new()
  $summaryParts.Add($headerEsc)
  if ($firstEscList.Count -gt 0) {
    $summaryParts.Add($firstHeaderEsc + ($firstEscList -join $nlEsc))
  }
  if ($totalSummaryLines -gt 0) {
    if ($shown.Count -gt 0) {
      $summaryBlock = $summaryHeaderEsc + ($shown -join $nlEsc)
      if ($shown.Count -lt $totalSummaryLines) {
        $truncNote = "...（共 $totalSummaryLines 行失败摘要，已显示前 $($shown.Count) 行，完整日志见当前步骤日志）"
        $summaryBlock += $nlEsc + $truncNote.Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
      }
      $summaryParts.Add($summaryBlock)
    } else {
      $truncNote = "...（共 $totalSummaryLines 行失败摘要，已显示前 0 行，完整日志见当前步骤日志）"
      $truncBlock = $summaryHeaderEsc + $truncNote.Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
      if (($baseBytes + $firstBytes + $tailBytes + [Text.Encoding]::UTF8.GetByteCount($truncBlock)) -le $maxBytes) {
        $summaryParts.Add($truncBlock)
      }
    }
  }
  while ($tailEscList.Count -gt 0) {
    $candidateTail = $tailHeaderEsc + ($tailEscList -join $nlEsc)
    $candidateLine = $prefix + ($summaryParts -join '') + $candidateTail
    if ([Text.Encoding]::UTF8.GetByteCount($candidateLine) -le $maxBytes) {
      break
    }
    $tailEscList.RemoveAt(0)
  }
  if ($tailEscList.Count -gt 0) {
    $summaryParts.Add($tailHeaderEsc + ($tailEscList -join $nlEsc))
  }
  $finalLine = $prefix + ($summaryParts -join '')
  if ([Text.Encoding]::UTF8.GetByteCount($finalLine) -ge 8192) {
    # 极端兜底：按 UTF-8 字节边界硬裁，避免劈裂多字节字符或 %XX 转义序列。
    $utf8Bytes = [Text.Encoding]::UTF8.GetBytes($finalLine)
    $limit = 8191
    while ($limit -gt 0 -and ($utf8Bytes[$limit] -band 0xC0) -eq 0x80) { $limit-- }
    $finalLine = [Text.Encoding]::UTF8.GetString($utf8Bytes, 0, $limit)
    if ($finalLine.EndsWith('%')) {
      $finalLine = $finalLine.Substring(0, $finalLine.Length - 1)
    } elseif ($finalLine.Length -ge 2 -and $finalLine[$finalLine.Length - 2] -eq '%') {
      $finalLine = $finalLine.Substring(0, $finalLine.Length - 2)
    }
  }
  Write-Host $finalLine
}

function ConvertTo-RedactedDiagnosticLine {
  param(
    [Parameter()]
    [AllowEmptyString()]
    [string] $Line = ''
  )

  if ($null -eq $Line) {
    return ''
  }
  $excerpt = $Line
  if ($excerpt.Length -gt 16384) {
    $cutLen = 16384
    if ([char]::IsHighSurrogate($excerpt[$cutLen - 1])) { $cutLen = 16383 }
    $excerpt = $excerpt.Substring(0, $cutLen)
  }
  # 脱敏 URI 凭据、Bearer/Authorization、复合键名与 JSON 凭据、独立 GitHub Token、Windows SID 及本地路径（盘符/UNC 优先保留 *.go 文件名与尾随 :line: 行号，其余兜底）。
  $excerpt = [regex]::Replace($excerpt, '(?<![A-Za-z0-9+.-])([A-Za-z][A-Za-z0-9+.-]*://)([^\s/@:"''<>]+:[^\s/@"''<>]+)@', '$1<redacted>@')
  $excerpt = [regex]::Replace($excerpt, '(?i)Bearer\s+[A-Za-z0-9._~+/=-]+', 'Bearer <redacted>')
  $excerpt = [regex]::Replace($excerpt, '(?i)(?<![A-Za-z0-9_.-])(["'']?[A-Za-z0-9_.-]*(?:token|password|passwd|secret|apikey|api_key|cookie|private_key)["'']?)\s*([:=])\s*(?:"[^"\r\n]*"|''[^''\r\n]*''|[^\s,;}\]]+)', '$1$2<redacted>')
  $excerpt = [regex]::Replace($excerpt, '(?i)(?<![A-Za-z0-9_.-])(["'']?authorization["'']?)\s*([:=])(?!\s*["'']?Bearer\s+<redacted>)\s*(?:"[^"\r\n]*"|''[^''\r\n]*''|[^\r\n,;}\]]+)', '$1$2 <redacted>')
  $excerpt = [regex]::Replace($excerpt, '(?<![A-Za-z0-9_])(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b', '<redacted-token>')
  $excerpt = [regex]::Replace($excerpt, '\bS-1-(?:0x[0-9a-fA-F]{1,12}|\d+)(?:-\d+)*\b', '<redacted-sid>')
  $excerpt = [regex]::Replace($excerpt, '(?i)(?<![A-Za-z0-9])[A-Za-z]:[\\/]+(?:[^\s"''<>|:\\/]+[\\/]+)*([^\s"''<>|:\\/]+\.go)(?=$|[\s"''<>|:])', '<redacted-path>/$1')
  $excerpt = [regex]::Replace($excerpt, '(?i)\\\\[^\s"''<>|:\\/]+[\\/]+[^\s"''<>|:\\/]+[\\/]+(?:[^\s"''<>|:\\/]+[\\/]+)*([^\s"''<>|:\\/]+\.go)(?=$|[\s"''<>|:])', '<redacted-path>/$1')
  $excerpt = [regex]::Replace($excerpt, '(?i)(?<![A-Za-z0-9])[A-Za-z]:[\\/][^\s"''<>|:]+', '<redacted-path>')
  $excerpt = [regex]::Replace($excerpt, '\\\\[^\s"''<>|:\\/]+[\\/][^\s"''<>|:]*', '<redacted-path>')
  $excerpt = [regex]::Replace($excerpt, '(?<![A-Za-z0-9:/])/(?:Users|home|tmp|var|private|root|opt|etc)/[^\s"''<>|:]+', '<redacted-path>')
  return $excerpt
}

function Write-RedactedLogFile {
  param(
    [Parameter(Mandatory)] [string] $SourcePath,
    [Parameter(Mandatory)] [string] $DestinationPath,
    [Parameter(Mandatory)] [string] $Step,
    [Parameter(Mandatory)] [string] $Arch,
    [Parameter(Mandatory)] [int] $ExitCode
  )

  # 打开前拦截源文件、目标目录、目标文件及临时文件的 ReparsePoint，禁止跟随符号链接读写。
  $sourceItem = Assert-NoReparsePoint -Path $SourcePath -ErrorMessage '拒绝从重解析点或符号链接读取日志'
  if ($null -eq $sourceItem -or $sourceItem.PSIsContainer) { return }
  $resolvedSource = $sourceItem.FullName
  $destDir = [IO.Path]::GetDirectoryName($DestinationPath)
  if ($destDir) {
    $destDirItem = Assert-NoReparsePoint -Path $destDir -ErrorMessage '拒绝向重解析点或非目录路径写入脱敏日志' -RequireDirectory
    if ($null -eq $destDirItem) {
      New-Item -ItemType Directory -Force -Path $destDir | Out-Null
      $null = Assert-NoReparsePoint -Path $destDir -ErrorMessage '拒绝向重解析点或非目录路径写入脱敏日志' -RequireDirectory
    }
  }
  $null = Assert-NoReparsePoint -Path $DestinationPath -ErrorMessage '拒绝覆盖重解析点或符号链接目标'
  $tmpPath = "$DestinationPath.tmp.$PID"
  $null = Assert-NoReparsePoint -Path $tmpPath -ErrorMessage '拒绝写入重解析点临时文件'

  $utf8NoBom = [Text.UTF8Encoding]::new($false)
  $writer = $null
  $moved = $false
  $pemBeginRegex = '(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $pemEndRegex = '(?i)-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $pemSingleLineRegex = '(?i)-----\s*BEGIN [A-Z0-9 ]*PRIVATE KEY\s*-----.*-----\s*END [A-Z0-9 ]*PRIVATE KEY\s*-----'
  $inPemPrivateKey = $false
  try {
    $writer = [IO.StreamWriter]::new($tmpPath, $false, $utf8NoBom)
    $writer.NewLine = "`n"
    $writer.WriteLine("# step=$Step arch=$Arch exit_code=$ExitCode")
    foreach ($line in [IO.File]::ReadLines($resolvedSource)) {
      $rawLine = $line
      if ($rawLine.Length -gt 16384) {
        $cutLen = 16384
        if ([char]::IsHighSurrogate($rawLine[$cutLen - 1])) { $cutLen = 16383 }
        $rawLine = $rawLine.Substring(0, $cutLen)
      }
      if ($inPemPrivateKey) {
        if ([regex]::IsMatch($rawLine, $pemEndRegex)) { $inPemPrivateKey = $false }
        continue
      }
      if ([regex]::IsMatch($rawLine, $pemBeginRegex)) {
        $writer.WriteLine('<redacted-private-key>')
        if (-not [regex]::IsMatch($rawLine, $pemSingleLineRegex)) { $inPemPrivateKey = $true }
        continue
      }
      $writer.WriteLine((ConvertTo-RedactedDiagnosticLine -Line $rawLine))
    }
    $writer.Dispose()
    $writer = $null
    Move-Item -LiteralPath $tmpPath -Destination $DestinationPath -Force
    $moved = $true
  } finally {
    if ($null -ne $writer) { $writer.Dispose() }
    if (-not $moved -and (Test-Path -LiteralPath $tmpPath -PathType Leaf)) {
      Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
    }
  }
}

function Assert-NoReparsePoint {
  param(
    [Parameter(Mandatory)] [string] $Path,
    [Parameter(Mandatory)] [string] $ErrorMessage,
    [switch] $RequireDirectory
  )
  $item = Get-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
  if ($null -eq $item) { return $null }
  if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 -or ($RequireDirectory -and -not $item.PSIsContainer)) {
    throw "${ErrorMessage}：$Path"
  }
  return $item
}

$stepPhase = 'toolchain'
$stepReason = 'unknown'
$failedPhase = $null
$failedReason = $null
$ownerMatchesUser = 'unknown'
$ownerMatchesDefaultOwner = 'unknown'
$ownerCategory = 'other'

if ($MyInvocation.InvocationName -ne '.') {
$env:CGO_ENABLED = '0'
try {
  if ((go env GOHOSTOS) -ne 'windows' -or (go env GOHOSTARCH) -ne $BuildArch) {
    $stepReason = 'toolchain-host-mismatch'
    throw '必须使用对应架构的原生Windows工具链'
  }
  $actualGo = (go env GOVERSION).Trim()
  $relRe = '^go(0|[1-9]\d*)\.(0|[1-9]\d*)(?:\.(0|[1-9]\d*))?$'
  $preRe = '^go(0|[1-9]\d*)\.(0|[1-9]\d*)(?:beta|rc)[1-9]\d*$'
  if ($actualGo -cnotmatch $relRe -and $actualGo -cnotmatch $preRe) {
    $stepReason = 'toolchain-version-mismatch'
    throw "无法识别工具链版本：$actualGo"
  }
  if ($actualGo -cmatch $relRe) {
    $goMajor = [int]$Matches[1]
    $goMinor = [int]$Matches[2]
    $goPatch = if ($Matches[3]) { [int]$Matches[3] } else { 0 }
    if ($goMajor -lt 1 -or ($goMajor -eq 1 -and $goMinor -lt 27) -or ($goMajor -eq 1 -and $goMinor -eq 27 -and $goPatch -lt 5)) {
      $stepReason = 'toolchain-version-mismatch'
      throw "必须使用 Go >= go1.27.5 工具链（当前：$actualGo）"
    }
  } elseif ($actualGo -cmatch $preRe) {
    $goMajor = [int]$Matches[1]
    $goMinor = [int]$Matches[2]
    if ($goMajor -lt 1 -or ($goMajor -eq 1 -and $goMinor -lt 28)) {
      $stepReason = 'toolchain-version-mismatch'
      throw "预发布 Go 工具链须 >= go1.28（当前：$actualGo）"
    }
  }
  if (-not [string]::IsNullOrEmpty($ExpectedGoVersion)) {
    $expectedGo = $ExpectedGoVersion
    if (-not $expectedGo.StartsWith('go', [System.StringComparison]::Ordinal)) { $expectedGo = 'go' + $expectedGo }
    if ($expectedGo -cnotmatch $relRe -and $expectedGo -cnotmatch $preRe) {
      $stepReason = 'toolchain-version-mismatch'
      throw "无法识别 DISPLAYKVM_GO_VERSION：$expectedGo"
    }
    if ($expectedGo -cmatch $relRe) {
      $expMajor = [int]$Matches[1]
      $expMinor = [int]$Matches[2]
      $expPatch = if ($Matches[3]) { [int]$Matches[3] } else { 0 }
      if ($expMajor -lt 1 -or ($expMajor -eq 1 -and $expMinor -lt 27) -or ($expMajor -eq 1 -and $expMinor -eq 27 -and $expPatch -lt 5)) {
        $stepReason = 'toolchain-version-mismatch'
        throw "DISPLAYKVM_GO_VERSION 必须 >= go1.27.5（当前：$expectedGo）"
      }
    } elseif ($expectedGo -cmatch $preRe) {
      $expMajor = [int]$Matches[1]
      $expMinor = [int]$Matches[2]
      if ($expMajor -lt 1 -or ($expMajor -eq 1 -and $expMinor -lt 28)) {
        $stepReason = 'toolchain-version-mismatch'
        throw "DISPLAYKVM_GO_VERSION 预发布版本须 >= go1.28（当前：$expectedGo）"
      }
    }
    if ($actualGo -cne $expectedGo) {
      $stepReason = 'toolchain-version-mismatch'
      throw "工具链版本（$actualGo）与 DISPLAYKVM_GO_VERSION（$expectedGo）不符"
    }
  }

  # PowerShell 生成 Windows 绝对缓存路径；不复用 Git Bash 的 /c/... 路径。
  $env:GOMODCACHE = Join-Path $Workspace 'desktop/.cache/gomod'
  $env:GOCACHE = Join-Path $Workspace 'desktop/.cache/build'
  $env:GOTMPDIR = Join-Path $Workspace 'desktop/.cache/tmp'
  New-Item -ItemType Directory -Force $env:GOMODCACHE, $env:GOCACHE, $env:GOTMPDIR | Out-Null

  $stepPhase = 'dependency-prefetch'
  $desktopGoMod = Join-Path $Workspace 'desktop/go.mod'
  $modules = Resolve-DesktopModules -GoModPath $desktopGoMod
  $env:GOPROXY = 'https://proxy.golang.org'
  $env:GOSUMDB = 'sum.golang.org'
  go -C (Join-Path $Workspace 'desktop') mod download @modules
  if ($LASTEXITCODE -ne 0) {
    $stepReason = 'dependency-download-failed'
    throw '锁定依赖预取失败'
  }
  $env:GOPROXY = 'off'
  $env:GOSUMDB = 'off'

  $stepPhase = 'test-logging'
  $testLogDirectory = Join-Path $RunnerTemp ('displaykvm-windows-tests-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory $testLogDirectory | Out-Null
  # 脱敏日志目录取改写 TEMP 之前的 $RunnerTemp，供工作流 upload-artifact 收集。
  $redactedRoot = Join-Path $RunnerTemp ('displaykvm-windows-logs-redacted-' + [Guid]::NewGuid().ToString('N'))
  $rootTestLog = Join-Path $testLogDirectory 'root.log'
  $rootVetLog = Join-Path $testLogDirectory 'root-vet.log'
  $desktopTestLog = Join-Path $testLogDirectory 'desktop.log'
  $desktopVetLog = Join-Path $testLogDirectory 'desktop-vet.log'
  $rootTestExitCode = -1
  $rootVetExitCode = -1
  $desktopTestExitCode = -1
  $desktopVetExitCode = -1

  $hadTemp = Test-Path Env:TEMP
  $hadTmp = Test-Path Env:TMP
  $hadGoTmpDir = Test-Path Env:GOTMPDIR
  $originalTemp = [Environment]::GetEnvironmentVariable('TEMP', 'Process')
  $originalTmp = [Environment]::GetEnvironmentVariable('TMP', 'Process')
  $originalGoTmpDir = [Environment]::GetEnvironmentVariable('GOTMPDIR', 'Process')
  $testTempCreated = $false
  $testsSucceeded = $false
  $testTempRoot = $null
  $localAppData = $null
  $actualOwnerSid = $null

  Push-Location -LiteralPath $Workspace
  try {
    $stepPhase = 'preflight-create'
    # Go 1.27+ 的 t.TempDir 也优先读取 GOTMPDIR；只改 TEMP/TMP 仍会落入 workspace 缓存路径。
    # 三者须在测试前统一到本次 GUID 根，runner 默认临时目录的祖先可能具有危险写入权限。
    # 仅为本步骤的测试及子进程选择当前账户 LocalAppData，不修改账户配置或任何 ACL。
    # 这里只检查目录身份，完整祖先安全策略仍由原生 settingslock 测试的生产入口执行。
    $localAppData = [Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData)
    if (-not [IO.Path]::IsPathFullyQualified($localAppData)) {
      $stepReason = 'invalidpath'
      throw 'LocalAppData必须是既存绝对目录'
    }
    $localAppData = [IO.Path]::GetFullPath($localAppData)
    $localDriveRoot = [IO.Path]::GetPathRoot($localAppData)
    if ($localDriveRoot -notmatch '^[A-Za-z]:\\$' -or ([IO.DriveInfo]::new($localDriveRoot)).DriveType -ne [IO.DriveType]::Fixed) {
      $stepReason = 'invalidpath'
      throw 'LocalAppData必须位于固定本地盘'
    }
    $localDirectory = Get-Item -LiteralPath $localAppData -Force
    if (-not $localDirectory.PSIsContainer -or ($localDirectory.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
      $stepReason = 'invalidpath'
      throw 'LocalAppData必须是普通非重解析目录'
    }
    $localAppData = $localDirectory.FullName
    $currentIdentity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $currentUserSid = $currentIdentity.User
    $testTempLeaf = 'displaykvm-native-tests-' + [Guid]::NewGuid().ToString('N')
    $testTempRoot = Join-Path $localAppData $testTempLeaf
    if (Test-Path -LiteralPath $testTempRoot) {
      $stepReason = 'path-already-exists'
      throw '测试临时目录名称已存在，拒绝复用'
    }
    # 不使用 -Force；只有独占创建成功后才记录归属，不能接管既有对象。
    New-Item -Path $localAppData -Name $testTempLeaf -ItemType Directory | Out-Null
    $testTempCreated = $true

    $stepPhase = 'preflight-validate'
    $ownerMatchesUser = 'unknown'
    $ownerMatchesDefaultOwner = 'unknown'
    $ownerCategory = 'other'
    $testTempDirectory = Get-Item -LiteralPath $testTempRoot -Force
    if (-not $testTempDirectory.PSIsContainer -or
        ($testTempDirectory.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 -or
        -not [string]::Equals($testTempDirectory.FullName, $testTempRoot, [StringComparison]::OrdinalIgnoreCase) -or
        -not [string]::Equals($testTempDirectory.Parent.FullName, $localAppData, [StringComparison]::OrdinalIgnoreCase)) {
      $stepReason = 'invalidpath'
      throw '测试临时根目录类型或路径不符'
    }
    $actualOwnerSid = (Get-Acl -LiteralPath $testTempRoot).GetOwner([Security.Principal.SecurityIdentifier])
    $tokenOwnerSid = $null
    # 默认对象 owner 可能不同于令牌 User；只输出关系与固定类别，不公开 SID、账户名或路径。
    # Owner 诊断读取失败或返回 null 时标记 unknown，不能因此替代原 owner guard 的真实异常。
    try { $tokenOwnerSid = $currentIdentity.Owner }
    catch { $tokenOwnerSid = $null }
    if ($null -ne $actualOwnerSid -and $null -ne $currentUserSid) {
      $ownerMatchesUser = 'false'
      if ($actualOwnerSid.Value -eq $currentUserSid.Value) {
        $ownerMatchesUser = 'true'
        $ownerCategory = 'current-user'
      }
    }
    if ($null -ne $actualOwnerSid -and $null -ne $tokenOwnerSid) {
      $ownerMatchesDefaultOwner = 'false'
      if ($actualOwnerSid.Value -eq $tokenOwnerSid.Value) { $ownerMatchesDefaultOwner = 'true' }
    }
    # 普通测试基目录与 ConfigDir 的 owner 策略一致，仅允许当前 User 或固定 SYSTEM/Administrators。
    # TokenOwner 仅用于诊断，不能作为信任来源；私有锁目录/文件仍由原测试严格核验 User 所有权。
    # GUID 根边界已在上方检查，普通祖先的 DACL 等完整安全策略仍由实际生产入口测试校验。
    if ($ownerCategory -eq 'other' -and $null -ne $actualOwnerSid -and
        @('S-1-5-18', 'S-1-5-32-544') -contains $actualOwnerSid.Value) {
      $ownerCategory = 'fixed-trusted-group'
    }
    Write-Host "Windows preflight owner_matches_user=$ownerMatchesUser owner_matches_default_owner=$ownerMatchesDefaultOwner owner_category=$ownerCategory"
    if (@('current-user', 'fixed-trusted-group') -notcontains $ownerCategory) {
      $stepReason = 'owner-mismatch'
      throw '测试临时根目录所有者必须是当前账户、SYSTEM或Administrators'
    }

    $env:TEMP = $testTempRoot
    $env:TMP = $testTempRoot
    $env:GOTMPDIR = $testTempRoot

    # 非零退出由下面显式处理，避免原生命令错误偏好提前打断输出捕获；
    # Tee 只复制 stdout/stderr，不改变测试参数，退出码须立即保存，失败不继续 desktop。
    $PSNativeCommandUseErrorActionPreference = $false

    $stepPhase = 'root-tests'
    go test ./cmd/... ./internal/... ./packaging/... -count=1 2>&1 | Tee-Object -FilePath $rootTestLog
    $rootTestExitCode = $LASTEXITCODE
    if ($rootTestExitCode -ne 0) {
      $failedPhase = $stepPhase
      $failedReason = 'go-test-failed'
      try { Write-TestFailureAnnotation -Phase 'root' -LogPath $rootTestLog -TestExitCode $rootTestExitCode }
      catch { Write-Host '::error::无法生成root测试摘要；完整输出见当前步骤日志。' }
      finally { exit $rootTestExitCode }
    }

    $stepPhase = 'root-vet'
    # Windows Win32 syscall 封装已完成 unsafe.Pointer 合规修复，执行全量 go vet（含 unsafeptr）。
    go vet ./cmd/... ./internal/... ./packaging/... 2>&1 | Tee-Object -FilePath $rootVetLog
    $rootVetExitCode = $LASTEXITCODE
    if ($rootVetExitCode -ne 0) {
      $failedPhase = $stepPhase
      $failedReason = 'go-vet-failed'
      try { Write-TestFailureAnnotation -Phase 'root-vet' -LogPath $rootVetLog -TestExitCode $rootVetExitCode }
      catch { Write-Host '::error::无法生成root vet摘要；完整输出见当前步骤日志。' }
      finally { exit $rootVetExitCode }
    }

    $stepPhase = 'desktop-tests'
    go -C desktop test ./... -count=1 2>&1 | Tee-Object -FilePath $desktopTestLog
    $desktopTestExitCode = $LASTEXITCODE
    if ($desktopTestExitCode -ne 0) {
      $failedPhase = $stepPhase
      $failedReason = 'go-test-failed'
      try { Write-TestFailureAnnotation -Phase 'desktop' -LogPath $desktopTestLog -TestExitCode $desktopTestExitCode }
      catch { Write-Host '::error::无法生成desktop测试摘要；完整输出见当前步骤日志。' }
      finally { exit $desktopTestExitCode }
    }

    $stepPhase = 'desktop-vet'
    go -C desktop vet ./... 2>&1 | Tee-Object -FilePath $desktopVetLog
    $desktopVetExitCode = $LASTEXITCODE
    if ($desktopVetExitCode -ne 0) {
      $failedPhase = $stepPhase
      $failedReason = 'go-vet-failed'
      try { Write-TestFailureAnnotation -Phase 'desktop-vet' -LogPath $desktopVetLog -TestExitCode $desktopVetExitCode }
      catch { Write-Host '::error::无法生成desktop vet摘要；完整输出见当前步骤日志。' }
      finally { exit $desktopVetExitCode }
    }

    $testsSucceeded = $true
  } catch {
    # 在 finally 切换到 cleanup 阶段前冻结首次失败，防止 owner 预检被误报为清理失败。
    if ($null -eq $failedPhase) {
      $failedPhase = $stepPhase
      $failedReason = $stepReason
    }
    throw
  } finally {
    Pop-Location
    $stepPhase = 'cleanup'
    $stepReason = 'unknown'
    # 逐一还原 TEMP/TMP/GOTMPDIR 的本进程原值，也区分原本未定义；
    # 恢复或清理错误不能覆盖测试的原始失败退出码。
    $restoreFailed = $false
    try {
      if ($hadTemp) { $env:TEMP = $originalTemp }
      else { [Environment]::SetEnvironmentVariable('TEMP', $null, 'Process') }
    } catch {
      $restoreFailed = $true
      Write-Host '::warning::无法恢复本步骤TEMP进程变量。'
    }
    try {
      if ($hadTmp) { $env:TMP = $originalTmp }
      else { [Environment]::SetEnvironmentVariable('TMP', $null, 'Process') }
    } catch {
      $restoreFailed = $true
      Write-Host '::warning::无法恢复本步骤TMP进程变量。'
    }
    try {
      if ($hadGoTmpDir) { $env:GOTMPDIR = $originalGoTmpDir }
      else { [Environment]::SetEnvironmentVariable('GOTMPDIR', $null, 'Process') }
    } catch {
      $restoreFailed = $true
      Write-Host '::warning::无法恢复本步骤GOTMPDIR进程变量。'
    }
    if (-not $testsSucceeded) {
      $logEntries = @(
        @{ Step = 'root'; LogPath = $rootTestLog; ExitCode = $rootTestExitCode },
        @{ Step = 'root-vet'; LogPath = $rootVetLog; ExitCode = $rootVetExitCode },
        @{ Step = 'desktop'; LogPath = $desktopTestLog; ExitCode = $desktopTestExitCode },
        @{ Step = 'desktop-vet'; LogPath = $desktopVetLog; ExitCode = $desktopVetExitCode }
      )
      foreach ($entry in $logEntries) {
        if (Test-Path -LiteralPath $entry.LogPath -PathType Leaf) {
          try {
            if (-not (Test-Path -LiteralPath $redactedRoot)) {
              New-Item -ItemType Directory -Path $redactedRoot | Out-Null
            }
            $destPath = Join-Path $redactedRoot ($entry.Step + '.redacted.log')
            Write-RedactedLogFile -SourcePath $entry.LogPath -DestinationPath $destPath -Step $entry.Step -Arch $BuildArch -ExitCode $entry.ExitCode
          } catch {
            Write-Host "::warning::无法写入脱敏失败日志：$($entry.Step)"
          }
        }
      }
    } elseif ($redactedRoot -and (Test-Path -LiteralPath $redactedRoot)) {
      try {
        $redactedDir = Get-Item -LiteralPath $redactedRoot -Force
        if ($redactedDir.PSIsContainer -and ($redactedDir.Attributes -band [IO.FileAttributes]::ReparsePoint) -eq 0) {
          Remove-Item -LiteralPath $redactedRoot -Recurse -Force
        }
      } catch {
        Write-Host '::warning::无法清理脱敏日志目录，已忽略。'
      }
    }
    if ($testsSucceeded -and $testTempCreated -and -not $restoreFailed) {
      try {
        $testTempDirectory = Get-Item -LiteralPath $testTempRoot -Force
        # 清理时 owner 必须仍等于本次已准入的 User 或固定可信 owner 快照；
        # 不能仅复用旧分类，也不能因等于 TokenOwner 就信任后来变更的 owner。
        if (-not $testTempDirectory.PSIsContainer -or
            ($testTempDirectory.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0 -or
            -not [string]::Equals($testTempDirectory.FullName, $testTempRoot, [StringComparison]::OrdinalIgnoreCase) -or
            -not [string]::Equals($testTempDirectory.Parent.FullName, $localAppData, [StringComparison]::OrdinalIgnoreCase) -or
            (Get-Acl -LiteralPath $testTempRoot).GetOwner([Security.Principal.SecurityIdentifier]).Value -ne $actualOwnerSid.Value) {
          throw '本次临时根目录身份已改变，保留目录'
        }
        # 仅删除本次拥有的空根目录，不递归、不跟随链接，也不清理 LocalAppData 父目录。
        [IO.Directory]::Delete($testTempRoot, $false)
      } catch {
        Write-Host '本次测试临时目录非空或无法安全确认，已保留；未递归清理。'
      }
    } elseif ($testTempCreated) {
      Write-Host '测试未全部成功或临时变量未恢复，保留本次临时目录与RunnerTemp测试日志。'
    }
    if ($restoreFailed -and $testsSucceeded) {
      $stepReason = 'temp-restore-failed'
      throw '无法恢复本步骤TEMP/TMP/GOTMPDIR进程变量'
    }
  }
} catch {
  $diagnosticPhase = [string] $stepPhase
  $diagnosticReason = [string] $stepReason
  if ($null -ne $failedPhase) {
    $diagnosticPhase = [string] $failedPhase
    $diagnosticReason = [string] $failedReason
  }
  # 公开注释只含受控字段及 owner 关系，禁止使用可能带主机身份的 Message 或原始 SID。
  # 字段分别截断并复用 workflow 命令转义，总量远小于 8KiB；随后重抛原异常。
  $diagnosticPhase = $diagnosticPhase.Substring(0, [Math]::Min(32, $diagnosticPhase.Length))
  $diagnosticReason = $diagnosticReason.Substring(0, [Math]::Min(32, $diagnosticReason.Length))
  $diagnosticType = [string] $_.Exception.GetType().FullName
  $diagnosticType = $diagnosticType.Substring(0, [Math]::Min(96, $diagnosticType.Length))
  $diagnosticLine = [string] $_.InvocationInfo.ScriptLineNumber
  $diagnosticLine = $diagnosticLine.Substring(0, [Math]::Min(12, $diagnosticLine.Length))
  $diagnostic = "phase=$diagnosticPhase exceptionType=$diagnosticType scriptLine=$diagnosticLine reason=$diagnosticReason"
  if ($diagnosticPhase -eq 'preflight-validate') {
    $diagnostic += " owner_matches_user=$ownerMatchesUser owner_matches_default_owner=$ownerMatchesDefaultOwner owner_category=$ownerCategory"
  }
  $escaped = $diagnostic.Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
  Write-Host "::error title=Windows test step::$escaped"
  throw
}
}
