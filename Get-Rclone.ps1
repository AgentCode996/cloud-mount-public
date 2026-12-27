param([string]$ArchivePath='')
$ErrorActionPreference='Stop'
# Run explicitly by the user. No component is downloaded by CloudMount itself.
$Version='1.76.1'
$ZipHash='dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8'
$ExeHash='a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7'
$target=Join-Path $PSScriptRoot 'rclone.exe'
if(Test-Path -LiteralPath $target){
 if((Get-FileHash -Algorithm SHA256 -LiteralPath $target).Hash -eq $ExeHash){Write-Host 'Verified rclone already available.';return}
 throw 'An existing rclone.exe does not match this official release. Move it yourself before retrying; nothing overwritten.'
}
$temp=Join-Path ([IO.Path]::GetTempPath()) ('CloudMount-rclone-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $temp | Out-Null
try{
 if($ArchivePath){$zip=(Resolve-Path -LiteralPath $ArchivePath).Path}
 else{
  $zip=Join-Path $temp "rclone-v$Version-windows-amd64.zip"
  Invoke-WebRequest -Uri "https://downloads.rclone.org/v$Version/rclone-v$Version-windows-amd64.zip" -OutFile $zip
 }
 if((Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash -ne $ZipHash){throw 'Official rclone archive SHA-256 mismatch; no executable installed.'}
 Expand-Archive -LiteralPath $zip -DestinationPath $temp
 $engine=Join-Path $temp "rclone-v$Version-windows-amd64/rclone.exe"
 if(!(Test-Path -LiteralPath $engine) -or (Get-FileHash -Algorithm SHA256 -LiteralPath $engine).Hash -ne $ExeHash){throw 'Extracted rclone executable failed verification.'}
 if(Test-Path -LiteralPath $target){throw 'Destination appeared during download, refusing overwrite.'}
 [IO.File]::Copy($engine,$target,$false)
 Write-Host 'Official rclone verified and installed alongside CloudMount. Run or restart CloudMount.'
}finally{Remove-Item -LiteralPath $temp -Recurse -Force -ErrorAction SilentlyContinue}
