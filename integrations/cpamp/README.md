# CPAMP v2 多账号面板

## 官方 CPAMP `v2.0.0-beta.5` 及以上版本（推荐，零补丁）

从插件 `0.8.86` 开始，**无需对 CPAMP 源码打补丁或重新编译宿主**：

- 插件通过同源资源路由内置了自包含的 Qoder 账号工作台（`/v0/resource/plugins/<id>/panel`）与插件图标（`/v0/resource/plugins/<id>/logo.png`），兼容官方 CPAMP `v2.0.0-beta.5`–`beta.7` 的沙箱隔离策略与浅色/深色主题同步。
- CPAMP `v2.0.0-beta.5+` 已原生接入 CPA v8 `QuotaProvider`，凭证管理页面可直接显示与刷新 Qoder Credits。
- 如需限制工作台的公开只读资源接口，可在插件配置中设置 `panel_public_read: false`（关闭后 `/panel` 仅返回静态说明页，`/panel-accounts` 与 `/panel-account` 返回 `403`，凭证管理原生额度接口和 `/v0/management/<id>/accounts`、`/account` 仍可正常使用）。

---

## 历史版本补丁（仅适用于 CPAMP `v2.0.0-beta.2`）

以下内容仅保留供仍在使用旧版 CPAMP `bb85090e14b8903f27cf809e8d15bf7f65e5e895`（`2.0.0-beta.2`）的环境参考；新版 CPAMP（`v2.0.0-beta.5+`）**不要**应用此补丁。

`cpamp-v2.0.0-beta.2.patch` 适用于 CPAMP `bb85090e14b8903f27cf809e8d15bf7f65e5e895`（2.0.0-beta.2）。`qoder/` 是一起编入 Full Web 的组件、字体和吉祥物素材。

准备两个本地检出目录。先在插件仓库根目录记录组件位置，再进入匹配版本的 CPAMP 仓库。

```sh
make build
QODER_PANEL_SRC="$(pwd)/integrations/cpamp"
cd /path/to/cpamp
git apply --check "$QODER_PANEL_SRC/cpamp-v2.0.0-beta.2.patch"
git apply "$QODER_PANEL_SRC/cpamp-v2.0.0-beta.2.patch"
cp -R "$QODER_PANEL_SRC/qoder" apps/web/src/features/plugins/
npm ci
npm run build
npm --workspace apps/web run test -- src/features/plugins/qoder/QoderPanel.test.tsx
(cd apps/manager-server && go test ./cmd/cpa-manager-plus -run '^TestQoderPanelCompletedExternalUpgrade$')
```

插件的 `make build` 构建当前系统的动态库。在与 CPA 相同的平台和架构上执行，并使用产物 `qoder.so`。

使用生成的 Full Web 及 Manager Server 共同构建宿主。启动宿主后，在目标 CPA 的插件管理中启用全局插件开关和 Qoder。完成 OAuth 的账号会出现在 Qoder 菜单里。该页面使用当前 CPAMP 管理会话，可以在统一、国内和国际渠道插件间独立工作。

宿主仅在已解析的 Qoder 菜单资源路径完全匹配当前插件时加载内置组件。组件通过已认证的 CPAMP 管理桥读取账号列表和所选账号详情；插件的公开资源仅提供静态说明。外部 CPA 模式沿用宿主现有的管理凭证校验、转发和撤回逻辑。未安装此宿主适配的 CPAMP 打开 Qoder 菜单时会显示安装说明。
