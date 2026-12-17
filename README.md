# Qoder
把 Qoder 账号接到 [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)。登录时打开 Qoder 官网做 OAuth 授权。<br/><br/>
插件同时支持国内版和国际版。

## 安装

在 CLIProxyAPI 管理面板的插件市场配置中添加该仓库的json<br/>
`https://raw.githubusercontent.com/M1nt-Ch0c0/CLIProxyAPI-Qoder-Plugin/main/registry.json`
刷新后找到 Qoder 并安装。

插件市场打不开的时候，可以从 [Releases](https://github.com/M1nt-Ch0c0/CLIProxyAPI-Qoder-Plugin/releases) 下载和当前系统匹配的包，把里面的插件文件放到 CPA 的 `plugins` 目录

## 配置
在插件管理页面进行插件配置：
- `login_region`：选择新账号的登录地区（`cn` 国内版 / `intl` 国际版，默认 `cn`）。
- `panel_public_read`：控制是否允许内置 Qoder 账号工作台通过脱敏只读资源接口展示账号、额度与签到状态（默认开启；关闭后工作台仅显示说明页，凭证管理页面的原生额度接口不受影响）。

## 使用
在凭证管理页面，选择Qoder的OAuth认证，完成认证即可。<br/>
注意，在进行OAuth前请确认CN/INTL选择正确。

## CPAMP v2 账号工作台与原生额度

0.8.86 起内置自包含的 Qoder 账号工作台和同源图标资源，**官方 CPAMP `v2.0.0-beta.5` 及以上版本（含 `v2.0.0-beta.7`）无需修改或重新编译宿主即可开箱即用**：

- **插件扩展 → Qoder**：在内置工作台中选择国内或国际账号，查看可用 Credits、各额度池和当前每日签到窗口状态（停用账号不会触发上游查询；工作台在北京时间 10:00 切换领取窗口后自动刷新，领取操作由用户在 Qoder 客户端完成）。
- **凭证管理**：直接通过 CPA v8 原生额度协议（`QuotaProvider`）在凭证表格、卡片和详情中展示与刷新 Qoder Credits 及套餐类型。
- 如需关闭工作台的公开只读资源接口，可在插件配置中将 `panel_public_read` 设为 `false`。[CPAMP 集成说明](integrations/cpamp/README.md)

## 许可

本仓库由 [M1nt-Ch0c0](https://github.com/M1nt-Ch0c0) 维护。上游版权和许可证见 [LICENSE](LICENSE)。

