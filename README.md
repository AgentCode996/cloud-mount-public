# CloudMount 云盘挂载 2.0.0 · 开发候选
Windows 10/11 x64 桌面工具。把**已获授权的**云盘通过官方 rclone 后端挂载为本地固定盘或本地网络盘。需先安装 WinFsp 官方驱动。默认只读，避免误删；可写模式需确认，使用写缓存并检查待上传队列后才允许卸载。

正式公开源码：[AgentCode996/cloud-mount](https://github.com/AgentCode996/cloud-mount)；问题反馈：[Issues](https://github.com/AgentCode996/cloud-mount/issues)。公开源码仓库并非自动更新服务，默认更新源仍未配置。

## 公开源码与许可

项目自有代码、原创图标和文档版权：SimpleAI / AgentCode996（2026）。本公共源码采用未经修改的 [PolyForm Noncommercial License 1.0.0](LICENSE)，并附 [Required Notice](NOTICE)。这是限制商业用途的源码可见许可证，**不是 OSI 认可的开源许可证**。符合许可证的非商业用途可免费使用、修改和分发；个人无预期商业应用的使用以及教育、慈善、公益等组织的使用，具体以官方 LICENSE 原文的许可范围为准。

超出该许可的商业使用须另行征得权利人授权。请通过 [CloudMount Windows 正式公开仓库](https://github.com/AgentCode996/cloud-mount) 联系并安排私下沟通；不要在公开问题区提交商业敏感资料或账户凭据。第三方文件继续受各自原许可约束，项目许可证不取代第三方许可证。本段只作说明，许可权利和条件以 LICENSE 原文为准。

本仓库是基于已维护稳定版本重新整理的独立公共源码快照。早期私有版本、旧发行包及不完整的第三方再分发资产不在这里。公开版支持已获授权的 OpenList 独立服务、坚果云及通用 HTTPS WebDAV，也保留 rclone 的其他官方配置方式。仍不提供 UC、迅雷、夸克、百度、光鸭专用直连；rclone 独立由官方获取。

## 2.0 工作台（开发候选，不是正式发行）

在已完成 v1.0.3 Windows 固定盘/网络盘真实验证的挂载引擎基础上，新增独立的五页工作台：

- 云盘概览：已有授权配置、服务类型、当前挂载数，新增/管理/连接检测。独立 OpenList、坚果云、通用 HTTPS WebDAV；不偷取账号授权。
- 盘符挂载：固定盘或网络盘、子目录、只读/可写确认、缓存上限、打开和安全卸载。保持原 v1.0.3 引擎。
- 文件浏览：选择账号并主动读取目录，只读列出目录、文件名称和大小，进入目录、上一级，或者直接选当前目录挂载。文件内容与写操作通过系统资源管理器，不提供应用内下载、删除或编辑按钮。单次最多显示 1000 项。
- 传输与缓存：手动获取真实本地 rclone RC 快照，展示累计传输字节、平均速度、已完成传输数、累计错误、各可写盘待传/传输中/错误文件数及缓存使用。未知状态不显示为零。暂不提供云端文件逐项进度、多任务调度或中止控制。
- 设置与帮助：主窗口浅色/深色/跟随系统主题（设置保留；原生控件及弹窗沿用系统控件）、登录启动和只读自动恢复、可信 HTTPS 更新源、中文手册。

这不是 CloudDrive2 的复制品，不含任何专有代码或资源，不声称支持所有服务或功能。真实专用授权直连仍需相应平台审批。2.0 的隐藏原生 Win32 自检已在 Windows 实机验证（五页导航控件创建与显示状态、三种主窗口主题资源切换、无挂载配置，退出码 0）；实际可见界面的视觉对比、用户交互、真实账号与读写操作仍需独立验收，1.0.3 已完成的 Windows 测试记录见 [WINDOWS-TEST.md](WINDOWS-TEST.md)。

## 安装
解压应用 ZIP 到可信目录，按 SHA256SUMS.txt 核对文件，运行 Install.cmd（当前用户、桌面及开始菜单快捷方式），或直接运行 CloudMount.exe 便携使用。首次需要 [WinFsp 官方发行页](https://winfsp.dev/rel/) 的驱动，以及独立获取官方 rclone 1.76.1 Windows x64 组件；程序不自动下载或安装。退出所有挂载再关闭。卸载程序保留账户配置和缓存，避免误删未同步数据。安装器支持使用新包覆盖同一目录，账户数据与应用目录分开。此版本未签名，Windows 可能提醒来源；不建议关闭系统保护。

## 官方 rclone 组件（v1.0.1）
发行包不再附带第三方 rclone.exe 重新分发；构建和测试仍使用原版官方组件。安装后可运行应用目录中的 Get-Rclone.cmd，由你主动下载固定的官方 rclone 1.76.1 ZIP 并核验官方 SHA-256 及解压后的 exe；也可在有网络的电脑先下载官方 ZIP，离线用 PowerShell 运行 Get-Rclone.ps1 -ArchivePath "D:\...\rclone-v1.76.1-windows-amd64.zip"。脚本不会覆盖已有未核验文件。官方 ZIP： https://downloads.rclone.org/v1.76.1/rclone-v1.76.1-windows-amd64.zip 。校验清单： https://downloads.rclone.org/v1.76.1/SHA256SUMS 。ZIP SHA-256 为 dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8；exe SHA-256 为 a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7。也可以自行按官方清单核验并把 exe 放到 CloudMount.exe 同目录。已有 v1.0.0 官方引擎且哈希匹配的用户无需重新下载。程序仅启动匹配的该官方版本，安装/升级不会自动联网，不会覆盖不匹配的组件；卸载保留独立组件与账户数据。云盘实际访问仍需相应网络。

## 推荐：OpenList 聚合多个云盘（独立服务）
![CloudMount 配置图文预览（按源代码复刻，非实机截图）](assets/ConfigurationGuide.png)

1. 从 [OpenList 官方安装文档](https://openlistteam.github.io/OpenList-Docs/guide/installation/desktop) 获取并独立启动服务；CloudMount 不内置或自动下载 OpenList，不收集网盘 Cookie，不绕过平台授权。按 OpenList 官方指引在其管理页面添加已获授权的存储。
2. 在 OpenList 后台为 CloudMount 创建权限最小的用户，并开启「WebDAV 读取」。写入须由用户自行开启 WebDAV 管理及相关文件操作权限；建议先用只读。
3. CloudMount 点击「添加云盘」，选 OpenList，服务地址默认 http://127.0.0.1:5244；远程仅 HTTPS。本地 localhost 自动规范为 127.0.0.1，自动补 /dav/（反代前缀和已填写 /dav/ 会保留）。填写 OpenList 用户账户与密码，不是各网盘的登录密码。可打开配置的 OpenList 管理页、官方文档。
4. 点击「测试连接」，确认后只向填写的地址发 Depth:0 WebDAV PROPFIND，不写文件、不列文件名、不跟随重定向、不经过代理。成功表示根目录可读，不代表获得写权限或实际盘符已挂载。
5. 保存后在主界面选择该配置，点击「选择目录」，浏览其只读子目录并选择目标，根目录可留空。选择空闲盘符、本地固定驱动器或网络驱动器、保持只读，然后点击挂载。可写模式需另行明确确认，按需选择 VFS 缓存上限，卸载前确认写缓存无待上传。
6. 「管理配置」显示已保存云盘名称，可新增、编辑新版管理的配置（重新输入授权凭据）、测试根目录、删除本机配置。旧版其他协议可使用高级 rclone 配置；本机删除不会删除云端文件，已有挂载时拒绝删除。「操作记录」仅在本次运行保留最近状态，不记录密码，不是实时传输列表。
OpenList 官方 [WebDAV 权限与地址说明](https://openlistteam.github.io/OpenList-Docs/guide/advanced/webdav)。OpenList 是独立 AGPL-3.0 服务，本项目不包含其代码、资源或二进制，也不提供任何第三方账号的非官方授权捷径。

## 坚果云 / 通用 WebDAV / 其他配置
坚果云预设固定官方 https://dav.jianguoyun.com/dav/，填坚果云账户及官方安全选项生成的第三方应用密码（不是账号登录密码）。[官方使用说明](https://help.jianguoyun.com/?p=2622)。
其他已授权服务使用「通用 HTTPS WebDAV」；更高级的官方 rclone 后端点击「管理配置 → 高级 rclone 配置」。配置保存于当前用户的本机 rclone 配置文件；rclone 密码混淆不等于加密，可在高级配置中使用其官方加密方式，勿分享配置文件。GUI 编辑不读取已有密码，需重新输入。
以下专用供应商直连仍未实现（OpenList 只作为用户独立配置的合法桥接）：
- UC 网盘：未核实开放 WebDAV / 文件系统 API。官方帮助：https://drive.uc.cn/b/article?id=04773b0a2fde4ee1a210b044dc89e891
- 迅雷云盘：官方 [Thunder 云盘聚合](https://pc.xunlei.com/cloud_drive_hub/) 描述的是导入其他网盘，不是迅雷云盘的通用导出挂载接口。
- 夸克网盘：官方 CLI 账号授权与文件系统挂载不同；需有许可及完整文件操作 API。参考 https://github.com/quark-clouddrive/quarkclouddrive_offical 。
- 百度网盘：[官方开放平台](https://yun.baidu.com/open/platform) 与 [官方 Go SDK](https://github.com/baidu-netdisk/baidu-drive-sdk-go) 提供开发者 API；仍需合格开发者应用与专用适配，不在此版本直接支持。
- 光鸭云盘：官方开放平台提供合作方申请与有条件的设备授权及文件 API，需获得正式应用资格、配置可信后端及相应权限。当前 Windows 版尚未实现专用接入，也未获得可用于生产的授权。https://www.guangyapan.com/

如网盘服务商或你已获授权的服务器提供标准 WebDAV、SMB、S3 等接口，选对应 rclone 后端接入。没有正规接口，就不能用本工具将上述五家直接挂载。严禁使用来路不明的 Cookie/验证码/私有接口或他人应用密钥。支持范围见 https://rclone.org/ 。

## 使用
1. 添加账号，刷新，选择已配置云盘；目录留空为根。
2. 选空闲 D-Z 盘符和固定盘/网络盘模式。固定盘在资源管理器显示为本地盘；网络盘为网络类型，仍然通过云端读取，不是共享给他人。
3. 推荐只读。取消勾选后可写入、覆盖或删除云端数据，需确认。挂载完成可打开资源管理器。
4. 关闭正在读写的文件，等待上传完成，安全卸载。缓存不是独立备份，不得强制结束挂载进程。
5. V1.0.3 提供「检查更新」入口，可填写你信任的 HTTPS JSON 清单 URL，默认未配置。检查发现更高版本，展示版本、说明、下载地址和大小；经你同意下载 ZIP 并核对 SHA-256 和大小，校验失败不保留。校验成功后打开下载目录，由你安全卸载所有盘符、退出工具、解压安装包并运行安装器（保留配置和缓存）。SHA-256 只能核对清单声明的内容，不能证明发行者身份，请仅使用信任的发布源。

Windows 登录启动默认关闭，勾选后仅启动工具。如希望自动挂载，请先成功以只读模式挂载、选择盘符并点击「登录恢复」，明确确认保存。此后登录自动恢复这一只读配置；盘符冲突或未安装驱动则不会挂载。取消登录启动不会触发任何自动恢复，点击「登录恢复」可以取消已保存配置。可写挂载不允许自动恢复。安装程序不会自动挂载。

更新源 JSON 示例（仅格式示例，并无实际发行服务）：

```json
{"version":"1.1.0","notes":"新版说明","url":"https://your-trusted-host.example/CloudMount-v1.1.0-win64.zip","sha256":"64 位实际十六进制 SHA-256","size":123456}
```

size 为 ZIP 文件字节数，最多 512 MiB。HTTPS 地址必须属于你信任的发行者；私有仓库如需授权，应通过合规的访问方式提供可信清单和下载服务，本工具不会保存更新服务账号密码。

## 验证与限制
v1.0.3 使用云端 Linux 的真实同版 rclone RC 验证配置创建、修改、删除、根目录状态和合成目录浏览；模拟 WebDAV 验证无重定向连接测试、预设规范化。Windows 实机 v1.0.0 已发现错误的硬编码 mountType，v1.0.3 改为官方文档所述自动选择平台注册类型，并通过 mount/types 查询核实。Windows 实机随后恢复连接，使用同版实际 CloudMount Engine、官方 WinFsp 与固定 rclone 1.76.1，通过专用测试：W: 固定盘（Windows 类型 3）、X: 网络盘（类型 4）分别读取并核对 46 字节合成文件，随后安全卸载；总耗时 11.69 秒，测试退出码 0，测试文件和进程清理完毕。新增 windows_smoke_test.go，需明确设置 CLOUDMOUNT_WINDOWS_MOUNT_TEST=YES，使用官方固定 rclone 与空闲 W:/X:，仅测试回环虚构文件、读模式和安全卸载；默认不执行。Windows 64 位原生程序交叉编译；已在 Windows 实机验证 WinFsp 固定盘、网络盘、只读文件读取和安全卸载；未实测实际 GUI、快捷方式、登录启动、自动恢复或任何真实网盘账号；HTTPS 模拟发布源测试了版本判断、下载、SHA-256 校验和错误文件拒绝，设置测试验证默认无自动挂载、仅保存只读和取消；云端真实 rclone 验证了图形 WebDAV 配置底层 API 的持久化和密码混淆（并非加密）。初次实际使用建议只读一个小目录测试。程序进程异常退出时可能残留挂载，先等待写入完成，勿强制退出后台进程。

## 开发与正式发行
仓库仅包含源代码、图标、文档和构建脚本；不包含 rclone 二进制、用户配置、账号令牌和本地产物。Windows x64 构建使用 Go 1.27.5，从 rclone 官方下载地址拉取固定版本并核对 SHA-256 仅用于测试；发行 ZIP 不含该二进制。GO-LICENSES.txt 包含 Go 1.27.5 运行时和 Windows 构建所用 vendored 库的官方许可声明，THIRD_PARTY.txt 记录依赖来源。
- Windows 开发环境：安装 Go 1.27.5 后执行 `./scripts/Build-Windows.ps1 -Version 2.0.0`。
- GitHub Actions：main、PR、标签和手动触发只在临时运行器构建、测试、自检、压缩并核对 SHA-256；不会上传安装包或自动建立 Release。公开二进制需权利人另行明确授权后手动发布。
- 私有 GitHub 仓库的 Release 不等于公开更新源：更新客户端目前仅支持可直接访问的可信 HTTPS JSON 清单与 ZIP，未内嵌 GitHub 令牌。用户尚未授权更新服务时，不配置更新源。
