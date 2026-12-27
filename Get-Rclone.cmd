@echo off
powershell.exe -NoProfile -File "%~dp0Get-Rclone.ps1"
if errorlevel 1 pause
