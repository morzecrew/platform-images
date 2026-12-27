# Smoke test for the windows manifest's kill switch, on Windows. See
# images/xray/README.md, "The kill switch".
#
#   pwsh -File smoke-killswitch.ps1 <directory the windows manifest is unpacked in>
#
# For a disposable machine, as an administrator: it cuts the machine off, a few
# minutes in all, and takes over its default route. What it proves, it proves
# by a capture of what leaves by the machine's own interface, the uplink, not
# by a request that fails. Whatever happens to it, a scheduled task takes the
# filters out after ten minutes.
param([Parameter(Mandatory)][string]$Root)
$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path $Root).Path
$work = Join-Path ([IO.Path]::GetTempPath()) ("killswitch-smoke-" + [guid]::NewGuid())
$status = '127.0.0.1:17895'
# Addresses nobody has: a packet to one on the uplink left around the TUN.
$sink = '198.51.100.10'
$sink6 = '2001:db8::20'
$route = Get-NetRoute -DestinationPrefix 0.0.0.0/0 | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
$uplink = $route.InterfaceAlias
$gateway = $route.NextHop
$own = (Get-NetIPAddress -InterfaceAlias $uplink -AddressFamily IPv4).IPAddress
$resolver = (Get-DnsClientServerAddress -InterfaceAlias $uplink -AddressFamily IPv4).ServerAddresses[0]

function Fail([string]$why) {
    Write-Host "FAIL: $why"
    foreach ($f in Get-ChildItem $work -File -Include *.log -Recurse -ErrorAction Ignore) { Write-Host "--- $f"; Get-Content $f -Tail 40 | Write-Host }
    throw $why
}
function Pass([string]$what) { Write-Host "ok: $what" }
function Wait-For([int]$Seconds, [string]$What, [scriptblock]$Test) {
    $end = (Get-Date).AddSeconds($Seconds)
    while (-not (& $Test)) {
        if ((Get-Date) -gt $end) { Fail "after $Seconds s, still not: $What" }
        Start-Sleep -Milliseconds 250
    }
}

# killswitch.exe of a payload, run as its service runs it.
function Start-KillSwitch([string]$Payload, [string]$Bypass = '', [string]$State = 'on') {
    $env:KILLSWITCH = $State; $env:BYPASS = $Bypass; $env:KILLSWITCH_LISTEN = $status
    Start-Process -PassThru -WindowStyle Hidden "$work\$Payload\killswitch.exe" run -RedirectStandardError "$work\ks.log" -RedirectStandardOutput "$work\ks-out.log"
}
function Stop-KillSwitch { Get-Process killswitch -ErrorAction Ignore | Stop-Process -Force -PassThru | Wait-Process }
function Get-Status { (& curl.exe -s -w '%{http_code}' --max-time 5 "http://$status/") -join ' ' }
function Wait-Status([string]$Like) { Wait-For 15 "the kill switch answers $Like" { (Get-Status) -like $Like } }
# How many of its filters Windows holds, persistent and boot-time, and how
# many boot-time ones it has for its next boot.
function Get-Filters {
    netsh wfp show state file="$work\state.xml" | Out-Null
    netsh wfp show boottimepolicy file="$work\boot.xml" | Out-Null
    $state = Get-Content "$work\state.xml" -Raw
    $flags = [regex]::Matches($state, '(?s)<filterKey>\{b4f12f2c-.*?<flags(?: numItems="\d+">(.*?)</flags>|/>)') | ForEach-Object { $_.Groups[1].Value }
    [pscustomobject]@{
        Passing = @($flags -notmatch 'PERSISTENT|BOOTTIME').Count
        Named = @([regex]::Matches($state, '(?s)<filterKey>\{b4f12f2c-01ff.*?</filterCondition>') | Where-Object Value -match 'FWPM_CONDITION_INTERFACE_MAC_ADDRESS').Count
        Persistent = @($flags -match 'PERSISTENT').Count
        Boottime = @($flags -match 'BOOTTIME').Count
        AtBoot = [regex]::Matches((Get-Content "$work\boot.xml" -Raw), '<valueName>\{b4f12f2c-').Count
        Hard = @($flags -match 'CLEAR_ACTION_RIGHT').Count
        Any = [regex]::Matches($state, 'b4f12f2c-').Count
    }
}
# Each rule as both, and for the next boot too: Windows drops the boot-time
# copy of a filter deleted and added under one key in one transaction, and
# what is left then lets everything out from the network's start until the
# filter engine's. None is a hard permit, which would let in what Windows
# Firewall blocks: a runner has no LAN device to show it with. And with the TUN
# up, one that is neither: guests' permit, for the adapters it names. WSL2's
# mirrored mode, whose adapter it must not, is no mode to test on a runner.
function Assert-Filters([string]$When, [int]$Passing = 0) {
    $f = Get-Filters
    if (-not $f.Persistent -or $f.Persistent -ne $f.Boottime -or $f.Boottime -ne $f.AtBoot -or $f.Hard -or $f.Passing -ne $Passing -or $f.Named -ne $Passing) { Fail "${When}, the filters are $f" }
    Pass "$When, $($f.Persistent) rules are in, each as a persistent and a boot-time filter, the next boot's too$(if ($Passing) { ', and one lets guests in' })"
}

# A payload's Xray, with a SOCKS inbound, and with -Tun the TUN: what enters
# goes out directly, but the sink, which it drops.
function Start-Xray([string]$Payload, [switch]$Tun) {
    $in = @(@{ listen = '127.0.0.1'; port = 17891; protocol = 'socks'; settings = @{ udp = $true } })
    if ($Tun) {
        $in += @{ tag = 'tun'; protocol = 'tun'
            settings = @{ name = 'dotdash'; MTU = 1500; gateway = @('198.19.0.1/30'); dns = @('198.19.0.2')
                autoSystemRoutingTable = @('0.0.0.0/0'); autoOutboundsInterface = 'auto'; autoSystemWfpBlockLeak = @('dns', 'misconfigtun') }
            sniffing = @{ enabled = $true; destOverride = @('fakedns', 'http', 'tls') } }
    }
    @{  log = @{ loglevel = 'warning' }
        dns = @{ tag = 'lookup'; queryStrategy = 'UseIPv4'; servers = @('fakedns', '8.8.8.8') }
        fakedns = @(@{ ipPool = '198.18.0.0/16'; poolSize = 65535 })
        inbounds = $in
        outbounds = @(@{ tag = 'direct'; protocol = 'freedom'; streamSettings = @{ sockopt = @{ domainStrategy = 'UseIPv4' } } }
            @{ tag = 'block'; protocol = 'freedom'; settings = @{ firewall = @(@{ action = 'block'; delay = 0; logLevel = 'none' }) } }, @{ tag = 'dns'; protocol = 'dns' })
        routing = @{ rules = @(@{ inboundTag = @('lookup'); outboundTag = 'direct' }
                @{ inboundTag = @('tun'); port = '53'; outboundTag = 'dns' }, @{ ip = @("$sink/32"); outboundTag = 'block' }) }
    } | ConvertTo-Json -Depth 9 | Set-Content -Encoding ascii "$work\xray.json"
    Start-Process -WindowStyle Hidden "$work\$Payload\xray.exe" 'run', '-c', "$work\xray.json" -RedirectStandardOutput "$work\xray.log" -RedirectStandardError "$work\xray-err.log"
    Wait-For 20 'Xray listens' { Get-NetTCPConnection -State Listen -LocalPort 17891 -ErrorAction Ignore }
    if ($Tun) { Wait-For 30 'a plain request goes through the TUN' { (Get-Plain) -like '204 198.18.*' } }
}
function Stop-Xray {
    Get-Process xray -ErrorAction Ignore | Stop-Process -Force -PassThru | Wait-Process
    Wait-For 10 'the TUN is gone' { -not (Get-NetAdapter dotdash -ErrorAction Ignore) }
}
# A request by a program that knows of no proxy: "<status> <address it went to>".
function Get-Plain([string]$Url = 'http://cp.cloudflare.com/generate_204', [string]$Curl = 'curl.exe', [string[]]$With = @()) {
    & $Curl @With -s -o NUL -w '%{http_code} %{remote_ip}' --max-time 6 $Url
}
function Connect([string]$To, [int]$Port) { # Connected, TimedOut, or why not: AccessDenied when a filter drops it
    $c = [Net.Sockets.TcpClient]::new(([Net.IPAddress]$To).AddressFamily)
    try { if ($c.ConnectAsync($To, $Port).Wait(1200)) { 'Connected' } else { 'TimedOut' } }
    catch { "$($_.Exception.InnerException.InnerException.SocketErrorCode)" } finally { $c.Dispose() }
}
function Send([string]$To, [int]$Port, [switch]$Bound, [string]$From) {
    $u = [Net.Sockets.Socket]::new(([Net.IPAddress]$To).AddressFamily, 'Dgram', 'Udp')
    try {
        # IP_UNICAST_IF, as a program does that keeps to an interface.
        if ($Bound) { $u.SetSocketOption('IP', 31, [Net.IPAddress]::HostToNetworkOrder([int]$route.ifIndex)) }
        if ($From) { $u.Bind([Net.IPEndPoint]::new([Net.IPAddress]$From, 0)) }
        $null = $u.SendTo([byte[]](1..20), [Net.IPEndPoint]::new([Net.IPAddress]$To, $Port))
    }
    catch { Write-Verbose "$_" } finally { $u.Dispose() }
}

# What left by the uplink while the block ran, one "<destination> <size>" a
# packet, and each once: to the sinks, to port 53 anywhere, and to -Also. A
# datagram to port 53 is a probe's, or a question somebody asked.
function Get-Left([scriptblock]$While, [string[]]$Also = @()) {
    pktmon filter remove | Out-Null
    pktmon filter add -p 53 | Out-Null
    foreach ($a in @($sink, $sink6) + $Also) { pktmon filter add -i $a | Out-Null }
    Remove-Item "$work\left.*" -ErrorAction Ignore
    pktmon start --capture --comp nics --pkt-size 0 --file-name "$work\left.etl" | Out-Null
    $code = $LASTEXITCODE
    try { & $While | Out-Null; Start-Sleep 1 } finally { pktmon stop | Out-Null; $code += $LASTEXITCODE }
    pktmon etl2txt "$work\left.etl" --out "$work\left.txt" | Out-Null
    if ($code + $LASTEXITCODE -ne 0) { Fail 'pktmon captured nothing to go by' }
    Select-String -Path "$work\left.txt" -Pattern '(\S+) > (\S+): (.*)' | ForEach-Object {
        $from, $to, $rest = $_.Matches[0].Groups[1..3].Value
        if (($from -eq $own -or $from.StartsWith("$own.") -or $from.StartsWith('2001:db8::10')) -and -not $rest.StartsWith('ICMP6, neighbor')) {
            "$to $(if ($rest -match 'length (\d+)') { $Matches[1] } elseif ($rest.StartsWith('258+')) { 'probe' } else { 'question' })"
        }
    } | Sort-Object -Unique
}
# One of each: programs' plain connections, sockets kept to the uplink or to
# its address, ping, IPv6, and DNS, to the resolver Windows has and to the
# router's address.
function Send-Probes {
    foreach ($p in 80, 443) { $null = Connect $sink $p }
    foreach ($p in 53, 443) { Send $sink $p }
    Send $sink 444 -Bound
    Send $sink 445 -From $own
    $null = Connect $sink 53
    ping.exe -n 1 -w 500 $sink | Out-Null
    $null = Connect $sink6 80
    Send $sink6 9
    foreach ($r in $resolver, $gateway) { Send $r 53; $null = Connect $r 53 }
}
$kinds = "$sink", "$sink.80", "$sink.443", "$sink.53", "$sink.444", "$sink.445", "$sink6.80", "$sink6.9", "$resolver.53", "$gateway.53"
# -Xray: it runs, and may ask the resolver Windows has, and a container reach
# the LAN, as any program here may.
function Assert-Held([string]$When, [scriptblock]$While = { Send-Probes }, [switch]$Xray) {
    $left = @(Get-Left -Also $gateway $While | Where-Object {
            (($_ -split ' ')[0] -in $kinds + "$gateway.83" -or $_ -like "$sink*") -and -not ($Xray -and ($_ -eq "$resolver.53 question" -or $_ -like "$gateway.83 *")) })
    if ($left) { Fail "$When, this left by ${uplink}: $($left -join '; ')" }
    Pass "$When, nothing leaves by the uplink"
}
# How long WSL2's datagrams to port 447 of the sink left by the uplink while
# the block ran: the longest burst, in ms, and how many bursts there were. It
# sends one every ms or so, all along.
function Get-Window([scriptblock]$While) {
    $sender = Start-Process -PassThru -WindowStyle Hidden wsl.exe '-d', 'killswitch-smoke', '-e', 'sh', '-c', "`"while :; do echo x; usleep 200; done | timeout 240 nc -u $sink 447`""
    Start-Sleep 3
    $null = Get-Left $While
    $sender | Stop-Process -Force
    wsl.exe -d killswitch-smoke killall nc 2>&1 | Out-Null
    $at = $first = $last = $null
    $spans = @()
    foreach ($line in [IO.File]::ReadLines("$work\left.txt")) {
        if ($line -match '\b\d\d:\d\d:\d\d\.\d{7}') { $at = [TimeSpan]$Matches[0] }
        if ($line -notmatch "$([regex]::Escape($own))\.\d+ > $([regex]::Escape($sink))\.447:") { continue }
        if ($last -and ($at - $last).TotalMilliseconds -gt 500) { $spans += ($last - $first).TotalMilliseconds; $first = $null }
        if (-not $first) { $first = $at }
        $last = $at
    }
    if ($last) { $spans += ($last - $first).TotalMilliseconds }
    if (-not (Select-String -Quiet -Path "$work\left.txt" -Pattern "198\.19\.0\.1\.\d+ > $([regex]::Escape($sink))\.447")) { Fail 'WSL2 sent nothing into the TUN' }
    [pscustomobject]@{ Bursts = $spans.Count; Longest = [double]($spans | Measure-Object -Maximum).Maximum }
}
# From here to its end, a datagram to the sink every few ms, from a plain
# socket and from one kept to the uplink.
function Start-Flood {
    Start-Process -PassThru -WindowStyle Hidden (Get-Process -Id $PID).Path '-NoProfile', '-Command', @"
`$a = [Net.Sockets.UdpClient]::new(); `$b = [Net.Sockets.UdpClient]::new()
`$b.Client.SetSocketOption('IP', 31, [Net.IPAddress]::HostToNetworkOrder([int]$($route.ifIndex)))
while (`$true) { foreach (`$u in `$a, `$b) { try { `$null = `$u.Send([byte[]](1..20), 20, '$sink', 446) } catch { } }; Start-Sleep -Milliseconds 2 }
"@
}

New-Item -ItemType Directory "$work\a", "$work\b", "$work\alone", "$work\around" | Out-Null
Copy-Item "$Root\*" "$work\a"
Copy-Item "$Root\*" "$work\b"
Copy-Item "$Root\killswitch.exe" "$work\alone"
Copy-Item (Get-Command curl.exe).Source "$work\around\curl.exe"
$rescue = "$env:SystemRoot\Temp\killswitch-rescue.exe"
Copy-Item "$Root\killswitch.exe" $rescue
Register-ScheduledTask killswitch-rescue -Force -User SYSTEM -RunLevel Highest -Trigger (New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(10)) `
    -Action (New-ScheduledTaskAction -Execute cmd.exe -Argument "/c taskkill /f /im killswitch.exe & taskkill /f /im xray.exe & $rescue off") | Out-Null
$flood = $tailscale = $null
try {
    # What this machine shares its connection with: a container behind WinNAT,
    # whose programs Windows sees too, so what it sends to the LAN is what
    # only the hold on its adapter stops, and WSL2 behind ICS. Both fetched
    # while there is a network.
    Start-Service docker
    docker run -d --name killswitch-smoke mcr.microsoft.com/windows/nanoserver:ltsc2025 ping -t 127.0.0.1 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail 'no container' }
    & curl.exe -fsSLo "$work\alpine.tgz" https://dl-cdn.alpinelinux.org/alpine/v3.22/releases/x86_64/alpine-minirootfs-3.22.0-x86_64.tar.gz
    wsl.exe --import killswitch-smoke "$work\wsl" "$work\alpine.tgz" --version 2 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail 'no WSL2' }
    wsl.exe -d killswitch-smoke true
    function Send-FromGuests {
        foreach ($to in "${sink}:81", "${gateway}:83") { docker exec killswitch-smoke curl.exe -s -o NUL --max-time 2 "http://$to/" }
        wsl.exe -d killswitch-smoke nc -w 1 $sink 82
        wsl.exe -d killswitch-smoke ping -c 1 -W 1 $sink
    }
    # Whether WSL2 gets through to the internet, and finds this PC by IPv6.
    function Test-Guest { wsl.exe -d killswitch-smoke nc -w 2 1.1.1.1 80 -e true; $LASTEXITCODE -eq 0 }
    $host6 = ((Get-NetIPAddress -InterfaceAlias 'vEthernet (WSL*' -AddressFamily IPv6).IPAddress -split '%')[0]
    function Test-GuestIPv6 {
        # -e: as given, not through WSL's own reading of a command line.
        $said = wsl.exe -d killswitch-smoke -e sh -c "ip -6 neigh del $host6 dev eth0; ping6 -c 1 -W 1 $host6%eth0; ip -6 neigh show $host6" 2>&1
        [bool]($said -match 'REACHABLE')
    }
    if (-not (Test-Guest) -or -not (Test-GuestIPv6)) { Fail 'without the kill switch, WSL2 does not get out, or finds no IPv6' }
    # A real IPv6 way out, which a hosted runner has not.
    New-NetIPAddress -InterfaceAlias $uplink -IPAddress 2001:db8::10 -PrefixLength 64 | Out-Null
    New-NetNeighbor -InterfaceAlias $uplink -IPAddress $sink6 -LinkLayerAddress 02-00-00-00-00-01 -State Permanent | Out-Null
    Start-Sleep 3 # duplicate address detection

    # The oracle: without the kill switch, each probe is seen to leave.
    $left = @(Get-Left -Also $gateway { Send-Probes; Send-FromGuests } | ForEach-Object { ($_ -split ' ')[0] })
    foreach ($k in $kinds + "$sink.81", "$gateway.83", "$sink.82") { if ($k -notin $left) { Fail "without the kill switch, the capture shows nothing to ${k}: $($left -join '; ')" } }
    Pass "without the kill switch, every probe is seen to leave by $uplink"
    $old = [Net.Sockets.TcpClient]::new('1.1.1.1', 80)
    $oldUdp = [Net.Sockets.UdpClient]::new('1.1.1.1', 443)
    $null = $oldUdp.Send([byte[]](1..20), 20)

    # On, with no Xray running.
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Assert-Filters 'once on'
    $left = @(Get-Left -Also 1.1.1.1 {
            try { $null = $old.GetStream().Write([Text.Encoding]::ASCII.GetBytes("GET / HTTP/1.0`r`n`r`n"), 0, 18) } catch { Write-Verbose "$_" }
            $null = $oldUdp.Send([byte[]](1..20), 20)
        } | Where-Object { $_ -match '^1\.1\.1\.1\.\d+ [1-9]' })
    if ($left) { Fail "connections from before still send: $($left -join '; ')" }
    Pass 'connections open before it send nothing more'
    Assert-Held 'with Xray down'
    Assert-Held 'with Xray down, from a container and WSL2' { Send-FromGuests }
    $left = @(Get-Left -Also $gateway { $script:lan = Connect $gateway 81; Send $gateway 137 })
    if ($lan -eq 'AccessDenied' -or -not ($left -like "$gateway.81*") -or -not ($left -like "$gateway.137*")) { Fail "the LAN is cut off: $lan; $($left -join '; ')" }
    if (-not ((Get-Left { Send 100.100.100.100 53 }) -like '100.100.100.100.53*')) { Fail 'DNS to 100.100.100.100 is dropped' }
    Pass 'the LAN is reached, but for its resolvers, and so is 100.100.100.100''s DNS'

    # The Xray beside it gets out, and no other.
    Start-Xray a
    if ((Get-Plain -With '-x', 'socks5h://127.0.0.1:17891') -notlike '204 *') { Fail 'the xray.exe beside killswitch.exe cannot get out' }
    Stop-Xray
    Start-Xray b
    if ((Get-Plain -With '-x', 'socks5h://127.0.0.1:17891') -like '204 *') { Fail 'an xray.exe elsewhere gets out' }
    Stop-Xray
    Pass 'the xray.exe beside it gets out, and one elsewhere does not'

    # bypass lets out what it names and nothing else, and a wrong entry nothing.
    Stop-KillSwitch
    $ks = Start-KillSwitch a "# a test`r`napp:$work\around\curl.exe"
    Wait-Status 'ok* 200'
    if ((Get-Plain http://1.1.1.1/ "$work\around\curl.exe") -notlike '301 *') { Fail 'the program bypass names cannot get out' }
    if ((Get-Plain http://1.1.1.1/) -notlike '000 *') { Fail 'with bypass, another program gets out' }
    Stop-KillSwitch
    $ks = Start-KillSwitch a "app:$work\around\curl.exe`nmark:0x80000"
    Wait-Status '*mark:0x80000* 503'
    if ((Get-Plain http://1.1.1.1/ "$work\around\curl.exe") -notlike '000 *') { Fail 'with a wrong entry in bypass, a program gets out' }
    Assert-Held 'with a wrong entry in bypass'
    if (Test-Path "$env:ProgramFiles\Tailscale") { Fail 'Tailscale is here, and this test stands in for it' }
    Stop-KillSwitch
    $ks = Start-KillSwitch a tailscale
    Wait-Status '*tailscale* 503'
    $tailscale = New-Item -ItemType Directory "$env:ProgramFiles\Tailscale"
    Copy-Item "$work\around\curl.exe" "$env:ProgramFiles\Tailscale\tailscaled.exe"
    Stop-KillSwitch
    $ks = Start-KillSwitch a tailscale
    Wait-Status 'ok* 200'
    if ((Get-Plain http://1.1.1.1/ "$env:ProgramFiles\Tailscale\tailscaled.exe") -notlike '301 *') { Fail 'with bypass=tailscale, tailscaled.exe cannot get out' }
    $left = @(Get-Left -Also 100.64.0.1 { Send 100.64.0.1 41641; Send 100.64.0.1 53 })
    if (-not ($left -like '100.64.0.1.41641*') -or $left -like '100.64.0.1.53*') { Fail "with bypass=tailscale, to the tailnet: $($left -join '; ')" }
    Assert-Held 'with bypass=tailscale'
    Pass 'bypass lets out the programs it names, and with tailscale the tailnet, but no DNS'

    # The TUN, and Xray stopped, killed and back under it, while programs send.
    Stop-KillSwitch
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Start-Xray a -Tun
    Assert-Filters 'with the TUN up' 1
    Assert-Held 'with the TUN up' -Xray
    Assert-Held -Xray 'with the TUN up, from a container and WSL2' { Send-FromGuests }
    Pass "a program's plain request goes through the TUN"

    # Guests: through the TUN by IPv4 while Xray runs, held at once when the
    # kill switch or Xray goes, whichever is first, and before Xray is stopped.
    if (-not (Test-Guest)) { Fail 'with the TUN up, WSL2 does not get out' }
    if (Test-GuestIPv6) { Fail 'with the TUN up, WSL2''s IPv6 comes in' }
    if ((& curl.exe -s -o NUL -w '%{http_code}' -X POST -H 'Origin: http://example.com' "http://$status/hold") -ne '403' -or -not (Test-Guest)) { Fail 'a web page can have guests held' }
    & curl.exe -s -o NUL -X POST "http://$status/hold"
    if (Test-Guest) { Fail 'after /hold, WSL2 still gets out' }
    Assert-Filters 'after /hold'
    Stop-Xray
    Start-Xray a -Tun
    Wait-For 10 'with another Xray, WSL2 gets out again' { Test-Guest }
    Stop-KillSwitch
    if (Test-Guest) { Fail 'with killswitch.exe gone and the TUN up, WSL2 still gets out' }
    Assert-Filters 'with killswitch.exe gone and the TUN up'
    Stop-Xray
    Assert-Held 'with killswitch.exe gone and then Xray, from a container and WSL2' { Send-FromGuests }
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Start-Xray a -Tun
    Wait-For 10 'WSL2 gets out again' { Test-Guest }
    Pass 'WSL2 goes through the TUN by IPv4, and only while the kill switch and Xray run'
    $kills = 10
    $window = Get-Window { foreach ($i in 1..$kills) { Get-Process xray | Stop-Process -Force; Start-Sleep 1; Start-Xray a -Tun; Start-Sleep 1 } }
    if ($window.Longest -gt 10) { Fail "WSL2 sent by the uplink for $($window.Longest) ms as Xray was killed" }
    Pass "of $kills kills of Xray, $($window.Bursts) let WSL2 send by the uplink, for $($window.Longest) ms at most"
    $flood = Start-Flood
    Assert-Held -Xray 'while Xray is killed twice and comes back' {
        foreach ($i in 1..2) { Start-Sleep 1; Stop-Xray; Start-Sleep 1; Start-Xray a -Tun }
    }
    Copy-Item "$work\left.txt" "$work\flood.txt"
    # An update: the kill switch of another payload, then its Xray, while the
    # old one runs on, no longer let out.
    Assert-Held -Xray 'while both move to another payload' {
        Stop-KillSwitch
        Start-Sleep 1
        $script:ks = Start-KillSwitch b
        Wait-Status 'ok* 200'
        Stop-Xray
        Start-Xray b -Tun
    }
    Assert-Held -Xray 'while the kill switch and then Xray are killed' { Stop-KillSwitch; Start-Sleep 1; Stop-Xray; Start-Sleep 2 }
    $flood | Stop-Process -Force
    Assert-Filters 'after all that'
    if (-not (Select-String -Quiet -Path "$work\flood.txt" -Pattern "198\.19\.0\.1\.\d+ > $([regex]::Escape($sink))\.446")) { Fail 'the programs that send all along sent nothing into the TUN' }
    Pass 'Xray is killed, restarted and updated behind the filters'

    # A guest's network made while no kill switch runs.
    wsl.exe --shutdown
    docker network rm -f killswitch-smoke-late 2>&1 | Out-Null
    docker network create -d nat killswitch-smoke-late | Out-Null
    docker run -d --name killswitch-smoke-late --network killswitch-smoke-late mcr.microsoft.com/windows/nanoserver:ltsc2025 ping -t 127.0.0.1 | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail 'no container on a network of its own' }
    Assert-Held 'with no kill switch running, from a container on a new network and WSL2 started anew' {
        Send-FromGuests
        docker exec killswitch-smoke-late curl.exe -s -o NUL --max-time 2 "http://${gateway}:83/"
    }
    docker exec killswitch-smoke-late cmd /c exit
    if ($LASTEXITCODE -ne 0) { Fail 'the container on a new network runs nothing' }
    wsl.exe -d killswitch-smoke -e true
    if ($LASTEXITCODE -ne 0) { Fail 'WSL2 started anew runs nothing' }

    # A start that cannot name Xray fails, answers no health check, and
    # leaves the filters as they were.
    $env:KILLSWITCH = 'on'
    & "$work\alone\killswitch.exe" run 2>&1 | Out-Null
    if ($LASTEXITCODE -ne 1 -or (Get-Status) -notlike '*000') { Fail 'with no xray.exe beside it, the kill switch starts' }
    Assert-Held 'after a start that failed'

    # off, while it runs and lets guests in: it puts nothing back when the
    # network changes.
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Start-Xray a -Tun
    & "$work\a\killswitch.exe" off
    if ($LASTEXITCODE -ne 0) { Fail 'off failed' }
    Stop-Xray
    Start-Xray a -Tun
    Stop-Xray
    $f = Get-Filters
    if ($f.Any -or $f.AtBoot) { Fail "after off, left behind: $f" }
    Wait-Status '*off* 503'
    Wait-For 20 'after off, a plain request goes out' { (Get-Plain) -match '^204 (?!198\.18\.)' }
    Stop-KillSwitch
    # KILLSWITCH=off takes them out too.
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Stop-KillSwitch
    $ks = Start-KillSwitch a '' off
    Wait-Status 'ok* 200'
    $f = Get-Filters
    if ($f.Any -or $f.AtBoot) { Fail "with KILLSWITCH=off, left behind: $f" }
    Pass 'off and KILLSWITCH=off leave nothing in Windows, and the network back'

    # With the payload gone, README.md's PowerShell takes them out.
    Stop-KillSwitch
    $ks = Start-KillSwitch a
    Wait-Status 'ok* 200'
    Stop-KillSwitch
    $readme = Get-Content "$PSScriptRoot\README.md" -Raw
    [regex]::Match($readme, '(?s)```powershell\r?\n(Add-Type.*?)```').Groups[1].Value | Set-Content "$work\rescue.ps1"
    powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$work\rescue.ps1"
    $f = Get-Filters
    if ($f.Any -or $f.AtBoot) { Fail "after README.md's way out, left behind: $f" }
    Wait-For 20 'after README.md''s way out, a plain request goes out' { (Get-Plain) -like '204 *' }
    Pass 'with no killswitch.exe left, README.md''s PowerShell takes the filters out'
}
finally {
    if ($flood) { $flood | Stop-Process -Force -ErrorAction Ignore }
    Get-Process killswitch, xray -ErrorAction Ignore | Stop-Process -Force
    & $rescue off
    if ($LASTEXITCODE -eq 0) { Unregister-ScheduledTask killswitch-rescue -Confirm:$false }
    pktmon stop | Out-Null
    Remove-NetIPAddress -InterfaceAlias $uplink -IPAddress 2001:db8::10 -Confirm:$false -ErrorAction Ignore
    docker rm -f killswitch-smoke killswitch-smoke-late 2>&1 | Out-Null
    docker network rm killswitch-smoke-late 2>&1 | Out-Null
    wsl.exe --unregister killswitch-smoke 2>&1 | Out-Null
    if ($tailscale) { Remove-Item -Recurse -Force $tailscale -ErrorAction Ignore }
}
