# Windows 实机安全测试记录（v1.0.3）

使用已存在的 WinFsp 2.0.23075 驱动、SHA-256 校验过的官方 rclone 1.76.1 Windows x64、及由当前源码交叉编译的 TestWindowsMountSmoke 实际 CloudMount Engine。该测试只运行本机回环 WebDAV 虚构内容，不访问真实账号、云端或用户数据。W:、X: 启动前确认空闲，退出后确认两盘符消失。测试产生的临时夹和进程全部清理。

```text
=== RUN   TestWindowsMountSmoke
    windows_smoke_test.go:117: Actual W: WinFsp mode=3, 46 synthetic bytes verified
    windows_smoke_test.go:130: W: safely unmounted
    windows_smoke_test.go:117: Actual X: WinFsp mode=4, 46 synthetic bytes verified
    windows_smoke_test.go:130: X: safely unmounted
--- PASS: TestWindowsMountSmoke (11.69s)
PASS
EXIT=0
```

上述记录验证了固定盘与网络盘的真实挂载、读取、卸载路径。它不代表已测试商业网盘直连、可写挂载、GUI 或开机恢复。修正前 v1.0.0 在 Windows RC 报 mountType 非注册类型；当前实现查询平台支持并交由 rclone 自动选择。
