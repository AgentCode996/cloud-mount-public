param([string]$Version='2.5.1',[switch]$BundleOpenList)
$ErrorActionPreference='Stop'
Set-Location (Join-Path $PSScriptRoot '..')
if($Version -notmatch '^\d+\.\d+\.\d+$') { throw 'Invalid semantic release version' }
if ((Get-Content core.go -Raw) -notmatch ('const Version = "' + [regex]::Escape($Version) + '"')) { throw 'Version tag does not match source version' }
if ((Get-Content Install.ps1 -Raw) -notmatch ("DisplayVersion='" + [regex]::Escape($Version) + "'")) { throw 'Installer version does not match source version' }
if ((Get-Content CHANGELOG.md -Raw) -notmatch ('(?m)^## v' + [regex]::Escape($Version) + '\b')) { throw 'Chinese changelog section missing' }

$EngineVersion='1.76.1'
$EngineSha='dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8'
$dist=Join-Path (Get-Location) 'dist'
$deps=Join-Path (Get-Location) 'third_party'
New-Item -ItemType Directory -Force $dist,$deps | Out-Null
$archive=Join-Path $deps "rclone-v$EngineVersion-windows-amd64.zip"
$engine=Join-Path $deps "rclone-v$EngineVersion-windows-amd64/rclone.exe"
if (-not (Test-Path $archive)) { Invoke-WebRequest -Uri "https://downloads.rclone.org/v$EngineVersion/rclone-v$EngineVersion-windows-amd64.zip" -OutFile $archive }
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash -ne $EngineSha) { throw 'Official rclone archive SHA-256 mismatch' }
Expand-Archive -LiteralPath $archive -DestinationPath $deps -Force
if (-not (Test-Path $engine)) { throw 'rclone extraction failed' }

# Actual Windows rclone control integration uses only synthetic local remotes.
$env:CLOUDMOUNT_RCLONE_TEST=$engine
& go test -buildvcs=false -v ./... 2>&1 | Tee-Object -FilePath (Join-Path $dist 'test-report.txt')
if ($LASTEXITCODE -ne 0) { throw 'Tests failed' }
& go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest gui --product-version $Version --file-version $Version --product-name CloudMount --file-description 'CloudMount 云盘挂载' --original-filename CloudMount.exe --icon assets/CloudMount.ico
if ($LASTEXITCODE -ne 0) { throw 'Windows icon/version resources failed' }
$env:GOOS='windows';$env:GOARCH='amd64';$env:CGO_ENABLED='0'
$exe=Join-Path $dist 'CloudMount.exe'
& go build -buildvcs=false -trimpath -ldflags '-s -w -H=windowsgui' -o $exe .
if ($LASTEXITCODE -ne 0) { throw 'Windows build failed' }
$p=Start-Process -FilePath $exe -ArgumentList '--self-test' -WindowStyle Hidden -Wait -PassThru
if ($p.ExitCode -ne 0) { throw 'Win32 runtime self-test failed' }
$p=Start-Process -FilePath $exe -ArgumentList '--ui-self-test' -WindowStyle Hidden -Wait -PassThru
if ($p.ExitCode -ne 0) { throw "Native dashboard self-test failed: $($p.ExitCode)" }
$actual=(Get-Item $exe).VersionInfo.FileVersion
if ($actual -notin @($Version, "$Version.0")) { throw "Executable version metadata mismatch: $actual" }
$uninstall=Join-Path $dist 'Uninstall.exe'
Push-Location cmd/uninstall
try { & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest gui --product-version $Version --file-version $Version --product-name CloudMount --file-description 'CloudMount 原生卸载程序' --original-filename Uninstall.exe --icon ../../assets/CloudMount.ico; if($LASTEXITCODE -ne 0){throw 'Uninstall resource generation failed'} } finally {Pop-Location}
& go build -buildvcs=false -trimpath -ldflags '-s -w -H=windowsgui' -o $uninstall ./cmd/uninstall
if($LASTEXITCODE -ne 0){throw 'Native uninstall build failed'}
$package=Join-Path $dist 'package'
New-Item -ItemType Directory -Force -Path $package | Out-Null
$files=@('README.md','CHANGELOG.md','Help.html','ConfigurationGuide.png','Install.cmd','Install.ps1','Uninstall.ps1','THIRD_PARTY.txt','LICENSE','NOTICE','rclone-COPYING.txt','GO-LICENSES.txt','Get-Rclone.cmd','Get-Rclone.ps1','OpenList-AGPL-3.0.txt','OpenList-SOURCE.txt')
foreach($file in $files) {if($file -eq 'ConfigurationGuide.png'){Copy-Item -LiteralPath assets/ConfigurationGuide.png -Destination (Join-Path $package $file) -Force}else{Copy-Item -LiteralPath $file -Destination (Join-Path $package $file) -Force}}
Copy-Item -LiteralPath $exe -Destination (Join-Path $package 'CloudMount.exe') -Force
Copy-Item -LiteralPath $uninstall -Destination (Join-Path $package 'Uninstall.exe') -Force
Copy-Item -LiteralPath assets/CloudMount.ico -Destination (Join-Path $package 'CloudMount.ico') -Force
if($BundleOpenList) {
 $olname='openlist-v4.2.10-windows-amd64.zip'
 $ol=Join-Path $deps $olname
 if(-not (Test-Path $ol)){Invoke-WebRequest -Uri 'https://github.com/OpenListTeam/OpenList/releases/download/v4.2.10/openlist-windows-amd64.zip' -OutFile $ol}
 if((Get-Item $ol).Length -ne 59999218 -or (Get-FileHash -Algorithm SHA256 $ol).Hash -ne 'e5317fb186a541558421ffebd4b0b9579d0292f9e884025f0b85994bbf6c7c81'){throw 'Official OpenList archive mismatch'}
 Copy-Item -LiteralPath $ol -Destination (Join-Path $package $olname) -Force
 $files+=@($olname)
}
$names=@($files+@('CloudMount.exe','CloudMount.ico','Uninstall.exe')) | Sort-Object
$checksums=foreach($file in $names) { "$( (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $package $file)).Hash.ToLowerInvariant() )  $file" }
[IO.File]::WriteAllLines((Join-Path $package 'SHA256SUMS.txt'),$checksums,(New-Object Text.UTF8Encoding($false)))
$zip=Join-Path $dist "CloudMount-v$Version-win64.zip"
Compress-Archive -LiteralPath (($names+@('SHA256SUMS.txt')) | ForEach-Object {Join-Path $package $_}) -DestinationPath $zip -Force
# Check ZIP contents after extracting; reject any changed file.
$verify=Join-Path $dist ('verify-'+[guid]::NewGuid().ToString('N'))
Expand-Archive -LiteralPath $zip -DestinationPath $verify
try {
 if ((Get-ChildItem $verify -File).Count -ne ($names.Count+1)) { throw 'Unexpected ZIP file count' }
 foreach($line in $checksums) {
  if($line -notmatch '^([a-f0-9]{64})  (.+)$'){throw 'Invalid checksum line'}
  if((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $verify $Matches[2])).Hash -ne $Matches[1]){throw 'ZIP member SHA-256 mismatch'}
 }
} finally {Remove-Item -LiteralPath $verify -Recurse -Force}
$hash=(Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLowerInvariant()
[IO.File]::WriteAllText((Join-Path $dist 'SHA256SUMS.txt'),"$hash  $(Split-Path $zip -Leaf)`n",(New-Object Text.UTF8Encoding($false)))
Write-Host "Verified package: $zip"

# Generate the standalone, current-user Setup.exe from the exact verified package.
Copy-Item -LiteralPath $zip -Destination cmd/setup/distribution.zip -Force
[IO.File]::WriteAllText((Join-Path (Get-Location) 'cmd/setup/distribution.sha256'),$hash,(New-Object Text.UTF8Encoding($false)))
Push-Location cmd/setup
try { & go run github.com/tc-hib/go-winres@v0.3.3 simply --arch amd64 --manifest gui --product-version $Version --file-version $Version --product-name CloudMount --file-description 'CloudMount 安装向导' --original-filename CloudMount-Setup.exe --icon ../../assets/CloudMount.ico; if($LASTEXITCODE -ne 0){throw 'Setup resource generation failed'} } finally {Pop-Location}
$setup=Join-Path $dist "CloudMount-v$Version-Setup.exe"
& go build -tags setup_embed -buildvcs=false -trimpath -ldflags '-s -w -H=windowsgui' -o $setup ./cmd/setup
if($LASTEXITCODE -ne 0){throw 'Setup compile failed'}
$p=Start-Process -FilePath $setup -ArgumentList '--self-test' -WindowStyle Hidden -Wait -PassThru
if($p.ExitCode -ne 0){throw 'Embedded setup package verification failed'}
$setupHash=(Get-FileHash -Algorithm SHA256 -LiteralPath $setup).Hash.ToLowerInvariant()
[IO.File]::WriteAllText((Join-Path $dist 'Setup-SHA256.txt'),"$setupHash  $(Split-Path $setup -Leaf)`n",(New-Object Text.UTF8Encoding($false)))
