$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot

# ErrorActionPreference does not turn a non-zero native exit code into an error, so check each one.
function Invoke-Native {
  param(
    [Parameter(Mandatory = $true)][string]$Name,
    [Parameter(Mandatory = $true)][scriptblock]$Command
  )
  & $Command
  if ($LASTEXITCODE -ne 0) {
    Write-Error "$Name failed with exit code $LASTEXITCODE"
    exit $LASTEXITCODE
  }
}

Invoke-Native "go mod tidy" { go mod tidy }
Invoke-Native "go vet" { go vet ./... }
# Pinned staticcheck. v0.8.2 needs Go >= 1.26; GOTOOLCHAIN=auto fetches it. v0.5.1 fails to compile under Go 1.27 (CI).
# -buildvcs=false keeps go list from failing when git rejects the repo owner. The linter does not stamp a binary.
Invoke-Native "staticcheck" {
  $prevGoFlags = $env:GOFLAGS
  if ([string]::IsNullOrEmpty($prevGoFlags)) {
    $env:GOFLAGS = "-buildvcs=false"
  } else {
    $env:GOFLAGS = "$prevGoFlags -buildvcs=false"
  }
  go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
  $code = $LASTEXITCODE
  if ($null -eq $prevGoFlags) {
    Remove-Item Env:GOFLAGS -ErrorAction SilentlyContinue
  } else {
    $env:GOFLAGS = $prevGoFlags
  }
  $global:LASTEXITCODE = $code
}
Invoke-Native "go test" { go test ./... }

New-Item -ItemType Directory -Force -Path dist | Out-Null
Invoke-Native "rsrc" { go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico internal/assets/tray.ico -o cmd/t3tray/rsrc.syso }
Invoke-Native "go build" { go build -ldflags "-H windowsgui" -o dist\t3tray.exe ./cmd/t3tray }

$makensis = Get-Command makensis -ErrorAction SilentlyContinue
if ($null -ne $makensis) {
  Invoke-Native "makensis" { & makensis installer\T3ServeTray.nsi }
} else {
  Write-Host "makensis not on PATH; skipped T3ServeTray-setup.exe (installer script is ready)."
}
