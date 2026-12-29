# Installs the freshly built app, launches it and plays a video through it.
$ErrorActionPreference = 'Stop'
$log = "$env:APPDATA\video-manger\server.log"
function Fail($msg) {
  if (Test-Path $log) { Get-Content $log -Tail 40 }
  throw $msg
}

$setup = (Get-ChildItem dist\VideoManger-Setup-*.exe)[0].FullName
Start-Process $setup -ArgumentList '/S' -Wait
$dir = "$env:ProgramFiles\Video Manger"
$exe = "$dir\Video Manger.exe"
if (-not (Test-Path $exe)) { Fail "not installed at $exe" }
netsh advfirewall firewall show rule name="Video Manger"
if ($LASTEXITCODE -ne 0) { Fail 'firewall rule missing' }

$movies = "$env:RUNNER_TEMP\My Movies"
New-Item -ItemType Directory -Force $movies | Out-Null
& "$dir\resources\bin\ffmpeg.exe" -v error -y -f lavfi -i testsrc=s=640x360:r=24:d=30 -f lavfi -i sine=d=30 -c:v mpeg4 -c:a mp3 "$movies\Old Movie.avi"
"1`n00:00:01,000 --> 00:00:03,000`nHello`n" | Out-File "$movies\Old Movie.en.srt" -Encoding utf8

# Launched the way Windows starts it at sign-in. Drop the ffmpeg this workflow
# put on PATH so only the bundled copy can be used.
$env:PATH = ($env:PATH -split ';' | Where-Object { $_ -notmatch 'build\\win\\bin' }) -join ';'
Get-Process 'Video Manger' -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep 5
Start-Process $exe -ArgumentList '--hidden'
$base = 'http://127.0.0.1:8080'
$up = $false
foreach ($i in 1..60) {
  try { $info = Invoke-RestMethod "$base/info"; $up = $true; break } catch { Start-Sleep 1 }
}
if (-not $up) { Fail 'server did not start' }
if ($info.app -ne 'video-manger') { Fail 'unexpected /info' }

$drives = (Invoke-WebRequest "$base/fs").Content
if ($drives -notmatch 'C:\\') { Fail 'drive list lacks C:' }

Invoke-WebRequest "$base/directories" -Method Post -Body @{ path = $movies } | Out-Null
foreach ($i in 1..30) {
  $videos = @(Invoke-RestMethod "$base/api/videos")
  if ($videos.Count -ge 1 -and $videos[0].id) { break }
  Start-Sleep 1
}
if (-not $videos[0].id) { Fail 'video not found by scan' }

$plan = Invoke-RestMethod "$base/api/videos/$($videos[0].id)/playback?caps=ac3"
$plan | ConvertTo-Json -Depth 5
if ($plan.mode -ne 'hls') { Fail "expected conversion, got $($plan.mode)" }
if ((Invoke-WebRequest "$base$($plan.subtitles[0].url)").Content.Length -lt 10) { Fail 'subtitles empty' }
$seg = Invoke-WebRequest ("$base" + $plan.url.Replace('index.m3u8', '3.ts'))
if ($seg.RawContentLength -lt 1000) { Fail 'segment too small' }

$udp = New-Object System.Net.Sockets.UdpClient
$udp.Client.ReceiveTimeout = 5000
$q = [Text.Encoding]::ASCII.GetBytes('VIDEO_MANGER_DISCOVER')
$udp.Send($q, $q.Length, '127.0.0.1', 8089) | Out-Null
$from = New-Object System.Net.IPEndPoint([System.Net.IPAddress]::Any, 0)
$reply = [Text.Encoding]::ASCII.GetString($udp.Receive([ref]$from))
if ($reply -notmatch '^VIDEO_MANGER 8080') { Fail "discovery replied '$reply'" }

$run = Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
if (-not ($run.PSObject.Properties.Value -match 'Video Manger.exe.*--hidden')) { Fail 'not set to start at sign-in' }

# Update to the newer build the way the app does it, with a local folder
# standing in for GitHub Releases.
$feed = Start-Process python -ArgumentList '-m', 'http.server', '8765', '--bind', '127.0.0.1', '--directory', 'dist-next' -PassThru -WindowStyle Hidden
$cfg = "$dir\resources\app-update.yml"
if ((Get-Content $cfg -Raw) -notmatch 'provider: github') { Fail 'updates are not set to come from GitHub' }
"provider: generic`nurl: http://127.0.0.1:8765`nupdaterCacheDirName: video-manger-updater" | Set-Content $cfg
$ready = $false
foreach ($i in 1..60) {
  try { Invoke-WebRequest 'http://127.0.0.1:8765/latest.yml' -TimeoutSec 2 | Out-Null; $ready = $true; break } catch { Start-Sleep 1 }
}
if (-not $ready) { Fail 'the test update server did not start' }
Write-Host "Update server ready after $i tries"
$began = Get-Date
Start-Process $exe -ArgumentList '--update'
$updated = $false
foreach ($i in 1..180) {
  Start-Sleep 1
  if ((Get-Item $exe -ErrorAction SilentlyContinue).VersionInfo.ProductVersion -notlike '99.*') { continue }
  try { Invoke-RestMethod "$base/info" -TimeoutSec 2 | Out-Null; $updated = $true; break } catch { }
}
Stop-Process $feed -Force
Write-Host "Updated: $updated after $([int]((Get-Date) - $began).TotalSeconds)s"
Get-Content "$env:APPDATA\video-manger\updater.log" -ErrorAction SilentlyContinue
if (-not $updated) {
  Get-Process "Video Manger", video_manger, "VideoManger-Setup*", elevate -ErrorAction SilentlyContinue | Format-Table Name, Id, StartTime
  (Get-Item $exe -ErrorAction SilentlyContinue).VersionInfo | Format-List FileVersion, ProductVersion
  Fail 'update did not install and restart'
}
if (@(Invoke-RestMethod "$base/api/videos").Count -ne 1) { Fail 'library lost in the update' }
netsh advfirewall firewall show rule name="Video Manger" | Out-Null
if ($LASTEXITCODE -ne 0) { Fail 'firewall rule lost in the update' }

# If the desktop app dies, the server must not be left behind.
Get-Process 'Video Manger' | Stop-Process -Force
foreach ($i in 1..15) {
  if (-not (Get-Process video_manger -ErrorAction SilentlyContinue)) { break }
  Start-Sleep 1
}
if (Get-Process video_manger -ErrorAction SilentlyContinue) { Fail 'server left running' }
Write-Host 'Smoke test passed'
