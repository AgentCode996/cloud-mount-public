$ErrorActionPreference='Stop'
$target=Join-Path $env:LOCALAPPDATA 'Programs\CloudMount'
$destExe=Join-Path $target 'CloudMount.exe'
if($PSScriptRoot -ne $target){throw 'Run uninstall from the installed directory.'}
if(Get-Process CloudMount -ErrorAction SilentlyContinue|Where-Object {$_.Path -eq $destExe}){throw 'Close CloudMount and safely unmount drives before uninstalling.'}
if(Get-Process rclone -ErrorAction SilentlyContinue|Where-Object {$_.Path -eq (Join-Path $target 'rclone.exe')}){throw 'Mounting engine still running. Do not force uninstall.'}
$runKey='HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$run=(Get-ItemProperty -Path $runKey -Name CloudMount -ErrorAction SilentlyContinue).CloudMount
if($run -and ($run.Trim('"') -eq $destExe -or $run -eq ('"'+$destExe+'" --login'))){Remove-ItemProperty -Path $runKey -Name CloudMount -ErrorAction SilentlyContinue}
$desktop=[Environment]::GetFolderPath('DesktopDirectory')
$group=Join-Path ([Environment]::GetFolderPath('Programs')) 'CloudMount'
$shell=New-Object -ComObject WScript.Shell
foreach($lnk in @((Join-Path $desktop 'CloudMount.lnk'),(Join-Path $group 'CloudMount.lnk'))){
 if(Test-Path -LiteralPath $lnk){if($shell.CreateShortcut($lnk).TargetPath -eq $destExe){Remove-Item -LiteralPath $lnk -Force}}
}
if((Test-Path -LiteralPath $group) -and !(Get-ChildItem -LiteralPath $group -Force)){Remove-Item -LiteralPath $group}
Remove-Item 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\CloudMount' -Force -ErrorAction SilentlyContinue
foreach($file in @('CloudMount.exe','CloudMount.ico','Help.html','ConfigurationGuide.png','README.md','CHANGELOG.md','THIRD_PARTY.txt','LICENSE','NOTICE','rclone-COPYING.txt','GO-LICENSES.txt','Get-Rclone.cmd','Get-Rclone.ps1','Install.cmd','Install.ps1','SHA256SUMS.txt','Uninstall.ps1')){
 $f=Join-Path $target $file;if(Test-Path -LiteralPath $f){Remove-Item -LiteralPath $f -Force}
}
if((Test-Path -LiteralPath $target) -and !(Get-ChildItem -LiteralPath $target -Force)){Remove-Item -LiteralPath $target}
Write-Host 'Uninstalled. Separately downloaded rclone, account configuration and cache retained for data protection.'
