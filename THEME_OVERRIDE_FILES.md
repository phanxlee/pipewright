# 登录后页面橙红主题调整副本清单

调整版以下列 `.1` 副本保存，原文件保持不动；两者通过 `scripts/theme-switch.sh` 在构建时互换。
调整版同时将 LOGO 统一替换为已去白底的 `logo.png`（`web/assets` 与 `/logo.png` favicon）。

| 原文件名 | 调整副本文件名 |
| --- | --- |
| `web/src/styles/tokens.css` | `web/src/styles/tokens.css.1` |
| `web/src/composables/useNaiveTheme.ts` | `web/src/composables/useNaiveTheme.ts.1` |
| `web/index.html` | `web/index.html.1` |
| `web/src/components/auth/PlatformLoginEntry.vue` | `web/src/components/auth/PlatformLoginEntry.vue.1` |
| `web/src/views/RunDetailContent.vue` | `web/src/views/RunDetailContent.vue.1` |
| `web/src/views/ServerTerminal.vue` | `web/src/views/ServerTerminal.vue.1` |
| `web/src/layouts/AppShell.vue` | `web/src/layouts/AppShell.vue.1` |
| `web/src/components/ops/AiOpsPanel.vue` | `web/src/components/ops/AiOpsPanel.vue.1` |
| `web/src/components/ops/AiOpsMessageList.vue` | `web/src/components/ops/AiOpsMessageList.vue.1` |
| `web/src/views/settings/SettingsSystemContent.vue` | `web/src/views/settings/SettingsSystemContent.vue.1` |

机器可读清单见 `theme-override.files`（每行 `原文件|副本`），Makefile 切换时会读取它。

构建方式：
- `make build pre`：切换到 `.1` 调整版源码（橙红主题 + 新 LOGO）并构建执行码。
- `make build`：恢复调整前源码并构建执行码；若当前已是调整前状态则直接构建。
- 两个命令均可重复执行（幂等）；若发现 `.0/.1/原文件` 状态混杂会中止，避免半切换。
