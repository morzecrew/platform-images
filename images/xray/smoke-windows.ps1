# Smoke test for xray's windows manifest, unpacked, on Windows. See
# images/xray/README.md, "On Windows".
#
#   pwsh -File smoke-windows.ps1 <directory the windows manifest is unpacked in>
#
# It runs the entrypoint as a native service would, with a SOCKS inbound on
# loopback, and fetches through it; it changes nothing on the machine. The
# kill switch has a test of its own, smoke-killswitch.ps1, which does.
param([Parameter(Mandatory)][string]$Root)
$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path $Root).Path
$work = Join-Path ([IO.Path]::GetTempPath()) ("xray-smoke-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path "$work\etc" | Out-Null
$entry = $null

function Fail([string]$why) {
    Write-Host "FAIL: $why"
    foreach ($f in "$work\out.log", "$work\err.log") {
        if (Test-Path $f) { Write-Host "--- $f"; Get-Content $f | Write-Host }
    }
    throw $why
}
function Pass([string]$what) { Write-Host "ok: $what" }

try {
    # The image's files and nothing else.
    $files = (Get-ChildItem -Recurse -File $Root | ForEach-Object { $_.FullName.Substring($Root.Length + 1) } | Sort-Object) -join ' '
    $want = 'geoip.dat geosite.dat killswitch.exe wintun-LICENSE.txt wintun.dll xray-entrypoint.exe xray.exe'
    if ($files -ne $want) { Fail "the manifest holds $files" }
    # amd64 PE files: the machine field after the PE signature.
    foreach ($b in 'xray.exe', 'xray-entrypoint.exe', 'killswitch.exe', 'wintun.dll') {
        $bytes = [IO.File]::ReadAllBytes("$Root\$b")
        $pe = [BitConverter]::ToInt32($bytes, 0x3c)
        if ([BitConverter]::ToUInt16($bytes, $pe + 4) -ne 0x8664) { Fail "$b is not an amd64 PE file" }
    }
    # Wintun's DLL as WireGuard signed it: unmodified, as its licence requires.
    $sig = Get-AuthenticodeSignature "$Root\wintun.dll"
    if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'WireGuard LLC') {
        Fail "wintun.dll's signature is $($sig.Status), by $($sig.SignerCertificate.Subject)"
    }
    if (-not (Select-String -Quiet -Pattern 'Prebuilt Binaries License' -Path "$Root\wintun-LICENSE.txt")) { Fail 'no Wintun licence' }
    # Xray is found beside the entrypoint, and run as a child: Windows has no exec.
    $version = & "$Root\xray-entrypoint.exe" version
    if ($LASTEXITCODE -ne 0 -or -not ($version -match '^Xray ')) { Fail "xray-entrypoint version: $version" }
    Pass 'amd64 binaries, Wintun signed by WireGuard with its licence, and the geodata; the entrypoint runs the Xray beside it'

    # The geoip rule has Xray read geoip.dat at start, from beside itself.
    $port = 10808
    @"
{
  "log": {"loglevel": "warning"},
  "inbounds": [{"tag": "socks", "listen": "127.0.0.1", "port": $port, "protocol": "socks", "settings": {"udp": true}}],
  "outbounds": [{"tag": "direct", "protocol": "freedom"}, {"tag": "block", "protocol": "freedom", "settings": {"firewall": [{"action": "block", "delay": 0, "logLevel": "none"}]}}],
  "routing": {"rules": [{"ip": ["geoip:private"], "outboundTag": "direct"}]}
}
"@ | Set-Content -Encoding ascii "$work\etc\config.json"
    $env:XRAY_SOURCE_DIR = "$work\etc"
    $env:XRAY_RUNTIME_DIR = "$work\run"
    $entry = Start-Process -PassThru -NoNewWindow -FilePath "$Root\xray-entrypoint.exe" -ArgumentList run `
        -RedirectStandardOutput "$work\out.log" -RedirectStandardError "$work\err.log"
    $up = $false
    foreach ($i in 1..40) {
        if ($entry.HasExited) { Fail "the entrypoint exited ($($entry.ExitCode))" }
        if ((Test-NetConnection 127.0.0.1 -Port $port -WarningAction SilentlyContinue).TcpTestSucceeded) { $up = $true; break }
        Start-Sleep -Milliseconds 500
    }
    if (-not $up) { Fail "nothing listens on $port after 20 seconds" }
    $xray = Get-CimInstance Win32_Process -Filter "ParentProcessId = $($entry.Id) AND Name = 'xray.exe'"
    if (-not $xray -or $xray.ExecutablePath -ne "$Root\xray.exe") { Fail "no $Root\xray.exe under the entrypoint" }
    Pass "Xray runs as the entrypoint's child, and listens on $port"

    $code = & curl.exe -sS -o NUL -w '%{http_code}' --max-time 15 -x "socks5h://127.0.0.1:$port" https://www.gstatic.com/generate_204
    if ($code -ne '204') { Fail "generate_204 through the SOCKS inbound answered $code" }
    Pass 'generate_204 answers 204 through the SOCKS inbound'

    # The healthcheck finds Xray running by asking Windows, with no /proc.
    $env:XRAY_HEALTHCHECK_PROXY = ''
    & "$Root\xray-entrypoint.exe" healthcheck 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail 'the liveness check does not see Xray' }
    $env:XRAY_HEALTHCHECK_PROXY = "socks5h://127.0.0.1:$port"
    & "$Root\xray-entrypoint.exe" healthcheck 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail 'the healthcheck through the SOCKS inbound fails' }
    Pass 'the healthcheck sees Xray running, and probes through it'
}
finally {
    # Xray too when the entrypoint is gone, so nothing keeps the port.
    if ($entry) {
        Get-CimInstance Win32_Process -Filter "ParentProcessId = $($entry.Id)" | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
        if (-not $entry.HasExited) { Stop-Process -Id $entry.Id -Force -ErrorAction SilentlyContinue }
    }
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}
