#requires -Version 5.1
<#
Builds src/bin/mcp-memory.exe, a stable path for client configs (for example mcp.json).
Run it again after code changes. The running exe may be locked by a client: Windows still
lets us rename it, so the old copy is moved aside and the new build takes its place.
The client picks the new build up when the MCP server is restarted.
#>
param(
    [string]$Output = (Join-Path $PSScriptRoot 'bin\mcp-memory.exe')
)

$ErrorActionPreference = 'Stop'
$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go -and (Test-Path 'C:\Program Files\Go\bin\go.exe')) { $go = 'C:\Program Files\Go\bin\go.exe' }
if (-not $go) { throw 'Go is not installed (winget install GoLang.Go)' }

$version = 'dev'
try { $version = (git -C $PSScriptRoot describe --tags --always --dirty 2>$null) } catch {}
if (-not $version) { $version = 'dev' }

New-Item -ItemType Directory -Force (Split-Path $Output) | Out-Null
# Older ".old" copies may still be locked by a running client: remove what we can, never fail on it.
Get-ChildItem "$Output.old*" -Force -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
$old = "$Output.old$(Get-Date -Format 'yyyyMMddHHmmss')"
if (Test-Path $Output) { Move-Item $Output $old -Force }

Push-Location $PSScriptRoot
try {
    $env:CGO_ENABLED = '0'
    & $go build -trimpath -ldflags "-s -w -X main.version=$version" -o $Output ./mcp-memory
    if ($LASTEXITCODE -ne 0) { throw "go build failed ($LASTEXITCODE)" }
} catch {
    if ((Test-Path $old) -and -not (Test-Path $Output)) { Move-Item $old $Output -Force }
    throw
} finally {
    Pop-Location
}

Get-ChildItem "$Output.old*" -Force -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
Write-Host "Built $Output ($version)"
Write-Host "mcp.json entry:"
@{ type = 'stdio'; command = ($Output -replace '\\', '/'); args = @('stdio') } | ConvertTo-Json -Compress | Write-Host
