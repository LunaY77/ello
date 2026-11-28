# Ello 设计中心（`design/`）

本目录维护 Ello 的全局视觉与交互设计事实源，实行**“先定设计稿，再写前端业务代码”**门禁。

## 文件分工与 Git 追踪边界

| 路径 | Git 追踪 | 职责说明 |
| :--- | :--- | :--- |
| `design/README.md` | **是** | 设计中心规范说明 |
| `design/DESIGN.md` | **是**（定稿后提交） | 权威视觉规范（表面明度、状态色、排版阶梯、组件几何与交互红线） |
| `design/tokens.css` | **是**（定稿后提交） | 与前端 `client/packages/app` 对齐的权威 CSS 变量定义 |
| `design/mockups/` | **否（`.gitignore` 忽略）** | 本地使用 OpenDesign MCP 产出的可交互 HTML 原型与过程草稿，不进入 Git 索引 |

## UI 设计定稿四象限门禁

凡涉及界面新增或改版的 GitHub Issue（挂载 `status:needs-design` 标签），进入前端编码前必须在本地 `design/mockups/<feature>/` 产出可交互原型，并通过以下检查：

1. **双主题切换**：支持 `Dark` 与 `Light` 实时切换，严禁硬编码脱离语义 Token 的颜色字面量；
2. **双语切换**：支持 `中文` 与 `English` 实时切换，长英文词组下无折行崩坏或截断丢失；
3. **五态完整**：覆盖空态（Empty）、加载态（Loading）、正常态（Normal）、错误态（Error）与窄视口边界态；
4. **人工拍板**：经浏览器实测截图确认无误并获明确批准后，将 Issue 标签更新为 `status:design-approved` 方可启动前端实现。
