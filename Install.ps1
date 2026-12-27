$ErrorActionPreference = 'Stop'
$target = Join-Path $env:LOCALAPPDATA 'Programs\CloudMount'
$destExe = Join-Path $target 'CloudMount.exe'
if (Get-Process CloudMount -ErrorAction SilentlyContinue | Where-Object {$_.Path -eq $destExe}) {throw 'Close CloudMount before installing.'}
if (Get-Process rclone -ErrorAction SilentlyContinue | Where-Object {$_.Path -eq (Join-Path $target 'rclone.exe')}) {throw 'Safely unmount all CloudMount drives before upgrading.'}
$files = @('CloudMount.exe','CloudMount.ico','Help.html','ConfigurationGuide.png','README.md','CHANGELOG.md','THIRD_PARTY.txt','LICENSE','NOTICE','rclone-COPYING.txt','GO-LICENSES.txt','Get-Rclone.cmd','Get-Rclone.ps1','Install.cmd','Install.ps1','Uninstall.ps1','Uninstall.exe','SHA256SUMS.txt','OpenList-AGPL-3.0.txt','OpenList-SOURCE.txt')
$ol='openlist-v4.2.10-windows-amd64.zip'
if(Test-Path -LiteralPath (Join-Path $PSScriptRoot $ol)){
 if((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $PSScriptRoot $ol)).Hash -ne 'e5317fb186a541558421ffebd4b0b9579d0292f9e884025f0b85994bbf6c7c81'){throw 'Official OpenList archive mismatch'}
 if((Test-Path -LiteralPath (Join-Path $target $ol)) -and (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $target $ol)).Hash -ne 'e5317fb186a541558421ffebd4b0b9579d0292f9e884025f0b85994bbf6c7c81'){throw 'Existing different OpenList archive; not overwritten'}
 $files+=@($ol)
}
foreach ($file in $files) { if (!(Test-Path -LiteralPath (Join-Path $PSScriptRoot $file))) {throw "Incomplete package: $file"} }
$checked=@{}
foreach ($line in Get-Content -LiteralPath (Join-Path $PSScriptRoot 'SHA256SUMS.txt')) {
 if ($line -notmatch '^([a-fA-F0-9]{64})  ([A-Za-z0-9._-]+)$') {throw 'Invalid checksum manifest'}
 $hash = $Matches[1]; $file = $Matches[2]
 if ($files -notcontains $file -or $file -eq 'SHA256SUMS.txt') {throw 'Unexpected checksum filename'}
 if ($checked.ContainsKey($file)) { throw "Duplicate checksum: $file" }
 $checked[$file]=$true
 if ((Get-FileHash -LiteralPath (Join-Path $PSScriptRoot $file) -Algorithm SHA256).Hash -ne $hash) {throw "Checksum mismatch: $file"}
}
foreach($file in $files){if($file -ne 'SHA256SUMS.txt' -and !$checked.ContainsKey($file)){throw "Missing checksum: $file"}}
New-Item -ItemType Directory -Force -Path $target | Out-Null
if ($PSScriptRoot -ne $target) {foreach ($file in $files) {Copy-Item -LiteralPath (Join-Path $PSScriptRoot $file) -Destination (Join-Path $target $file) -Force}}
# Optional separately downloaded engine: copy only the official, verified binary.
$engineHash='a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7'
$srcEngine=Join-Path $PSScriptRoot 'rclone.exe'
$dstEngine=Join-Path $target 'rclone.exe'
if($PSScriptRoot -ne $target -and (Test-Path -LiteralPath $srcEngine) -and !(Test-Path -LiteralPath $dstEngine)){
 if((Get-FileHash -Algorithm SHA256 -LiteralPath $srcEngine).Hash -eq $engineHash){[IO.File]::Copy($srcEngine,$dstEngine,$false)}
}
if(!(Test-Path -LiteralPath $dstEngine) -or (Get-FileHash -Algorithm SHA256 -LiteralPath $dstEngine).Hash -ne $engineHash){
 Write-Host 'Optional rclone component not installed. Run Get-Rclone.cmd in the installed directory to retrieve the verified official component; no automatic download.'
}
$shell = New-Object -ComObject WScript.Shell
$desktop = [Environment]::GetFolderPath('DesktopDirectory')
$programs = [Environment]::GetFolderPath('Programs')
$group = Join-Path $programs 'CloudMount'
New-Item -ItemType Directory -Force -Path $group | Out-Null
foreach ($lnk in @((Join-Path $desktop 'CloudMount.lnk'),(Join-Path $group 'CloudMount.lnk'))) {
 $sc=$shell.CreateShortcut($lnk); $sc.TargetPath=$destExe; $sc.WorkingDirectory=$target; $sc.IconLocation=(Join-Path $target 'CloudMount.ico')+',0'; $sc.Save()
}
$key='HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\CloudMount'
New-Item -Path $key -Force|Out-Null
$props=@{DisplayName='CloudMount';DisplayVersion='2.5.0';Publisher='CloudMount';InstallLocation=$target;DisplayIcon=(Join-Path $target 'CloudMount.ico');UninstallString=('"'+(Join-Path $target 'Uninstall.exe')+'"')}
foreach($name in $props.Keys) {New-ItemProperty -Path $key -Name $name -Value $props[$name] -PropertyType String -Force|Out-Null}
New-ItemProperty -Path $key -Name NoModify -Value 1 -PropertyType DWord -Force|Out-Null
Write-Host "Installed: $target"
Start-Process -FilePath $destExe
