# Qoder
把 Qoder 账号接到 [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)。登录时打开 Qoder 官网做 OAuth 授权。<br/><br/>
插件同时支持国内版和国际版。

## 安装

在 CLIProxyAPI 管理面板的插件市场配置中添加该仓库的json<br/>
`https://raw.githubusercontent.com/M1nt-Ch0c0/CLIProxyAPI-Qoder-Plugin/main/registry.json`
刷新后找到 Qoder 并安装。

插件市场打不开的时候，可以从 [Releases](https://github.com/M1nt-Ch0c0/CLIProxyAPI-Qoder-Plugin/releases) 下载和当前系统匹配的包，把里面的插件文件放到 CPA 的 `plugins` 目录

## 配置
在插件管理页面进行插件配置，可以选择CN/INTL

## 使用
在凭证管理页面，选择Qoder的OAuth认证，完成认证即可。<br/>
注意，在进行OAuth前请确认CN/INTL选择正确。

## CPAMP v2 账号工作台

此功能分支提供 CPAMP 2.0.0-beta.2 的多账号菜单。选择国内或国际账号，可以分别查看可用 Credits、各额度池和当前签到状态。停用账号不会触发上游查询。活动状态和余额单独读取，其中一项失败时仍可查看另一项。

工作台在北京时间 10:00 切换领取窗口后重新读取状态。领取操作由用户在 Qoder 客户端完成。CPA v8 的原生凭证额度接口也可按账号读取 Credits。

插件本体和配套的 CPAMP 宿主组件需要一起构建。市场中的已发布版本仍按上方安装说明使用。[分支构建与接入说明](integrations/cpamp/README.md)

## 许可

MIT，见 [LICENSE](LICENSE)。

