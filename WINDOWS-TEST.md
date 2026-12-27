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

## v2.0.0 开发候选隐藏原生界面自检

候选实际 Windows x64 EXE SHA-256：`3caea5d27cba3ab91f8d09639ea160f203047c34f43fe2223d285818addece3e`。在独立临时目录中使用 `--ui-self-test` 隐藏创建 Win32 窗口，逐项核实五个导航页面的子控件及显隐状态，依次切换浅色、深色及跟随系统的主窗体主题资源，确认未建立挂载；然后运行 `--self-test` 进行 Windows 盘符查询。

```text
UI_EXIT=0
WIN32_EXIT=0
Native dashboard verified
Test folder removed
```

未安装程序、未打开可见窗口、未读取现有账号或文件、未获取桌面截图。无测试盘符残留。2.0 原挂载核心与 v1.0.3 一样（core.go 除版本号外不变），此步骤未重新执行挂载；前述真实盘符验证结果仍明确归属 v1.0.3。此隐藏自检不是目视界面验收、实际点击用例或真实账号读写测试。
