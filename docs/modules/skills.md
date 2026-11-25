# Skill

Skill 是一段按需加载的任务说明：一个子目录内放置带 YAML frontmatter 的 `SKILL.md`，并可附带脚本、模板与参考文档。可用 skill 的名称和描述以固定格式注入系统指令（`SkillCatalogSource`），模型判断任务匹配时调用 [`skill` 工具](../tools/skill.md)加载正文，再按正文指引读取同目录下的附属文件。

## 1. 职责与边界

`ello_agent/skills/` 负责：

- skill 文件的发现、frontmatter 校验和用户级/项目级两级覆盖规则；
- `list_skills(environment, library)`：合并列出可用 skill 与被跳过的无效条目；
- `find_skill(environment, library, name)`：按覆盖优先级直接定位并读取单个 skill 正文；
- `SkillCatalogSource`：将可用 skill 列表作为系统指令贡献给上下文。

`skill` 工具本身位于 `ello_agent/tools/builtin/skill.py`，仅调用本包公开函数；装配规则由装配根（`ello/assembly/build.py`）决定。本包不负责文件热重载、skill 安装或包分发。

依赖端口：

- `Environment`：项目级 skill 经执行环境读取（`files.list` / `exists` / `get_info` / `read`）；
- `UserLibrary | None`（`ello_agent/library.py`）：用户级 skill 来源（`library.skills()`、`library.skill(name)`）；本机实现 `DirectoryLibrary(home)` 读取 `<home>/skills/`。为 `None` 时仅读取项目级；
- `ello_agent.context.git_root`：定位项目根；
- `ello_agent.frontmatter.split_frontmatter`：与 Agent 定义和 Memory 共用的 YAML frontmatter 拆分函数。

## 2. Skill 文件与覆盖规则

### 2.1 目录位置与优先级

| 级别 | 路径 |
| --- | --- |
| 用户级（`SkillLevel.USER`） | `UserLibrary` 提供；`DirectoryLibrary` 对应 `<ELLO_HOME>/skills/<name>/SKILL.md` |
| 项目级（`SkillLevel.PROJECT`） | `<项目根>/.ello/skills/<name>/SKILL.md` |

- **项目根**：执行目录向上最近的 `.git` 所在目录；不在 git 仓库内时取 `environment.cwd`。只读项目根下的 `.ello/skills`，不逐级收集子目录；
- **覆盖规则**：同名时项目级覆盖用户级；覆盖仅在有效 skill 之间发生——若项目级同名 skill 无效，它进入 `problems`，用户级有效版本仍然可用；
- **同路径去重**：当项目级与用户级指向同一文件（例如执行目录本身就是 `~`）时，仅按用户级计一次；
- **扫描规则**：只检查 `skills/` 下不以 `.` 开头的直接子目录（含指向目录的符号链接）；不含 `SKILL.md` 或 `SKILL.md` 是目录的子目录静默跳过，不递归查找更深层。

### 2.2 `SKILL.md` 格式与校验

```markdown
---
name: commit-message
description: Rules for writing commit messages in this repository. Use when creating a commit.
---

Every commit message must start with `[fixture]`, followed by a summary in the imperative mood.
```

| 规则项 | 约束 |
| --- | --- |
| `name` | 必填字符串；必须与所在目录名完全一致；匹配 `^[a-z0-9]+(-[a-z0-9]+)*$`，长度不超过 `MAX_NAME_CHARS = 64` |
| `description` | 必填字符串；连续空白（含换行）折叠为单个空格后非空，长度不超过 `MAX_DESCRIPTION_CHARS = 1024` |
| `disable-model-invocation` | 可选布尔值，默认 `false`；为 `true` 时不出现在 catalog 中，但仍可通过 `skill` 工具按名称加载 |
| 其他 frontmatter 字段 | 静默忽略，便于复用跨工具的 `SKILL.md` 文件 |
| 正文 | frontmatter 之后去首尾空白后必须非空 |
| 文件体积 | 上限 `MAX_SKILL_BYTES = 64 KiB`（65536 字节）；读取前由 `get_info` 检查 |

## 3. 公共契约（`ello_agent.skills`）

`ello_agent.skills` 导出：`SkillLevel`、`Skill`、`SkillProblem`、`SkillList`、`LoadedSkill`、`list_skills`、`find_skill`、`SkillCatalogSource`。

### 3.1 数据类型

```python
class SkillLevel(StrEnum):
    USER = "user"
    PROJECT = "project"


class Skill(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    name: str
    description: str             # 空白已折叠为单个空格
    path: Path                   # SKILL.md 路径
    level: SkillLevel
    model_invocable: bool        # disable-model-invocation 取反


class SkillProblem(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    path: Path                   # 出问题的 SKILL.md 或 skills 目录
    message: str


class SkillList(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    skills: tuple[Skill, ...]            # 合并后的有效 skill，按 name 排序
    problems: tuple[SkillProblem, ...]   # 无效项，按 path 排序


class LoadedSkill(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")
    skill: Skill
    body: str                    # 去首尾空白后的正文
```

### 3.2 加载函数

- **`list_skills(environment, library) -> SkillList`**：每次调用实时读取磁盘（不缓存），并发读取各候选目录（`asyncio.gather`）；目录不存在或非目录视为空，其他 `OSError` 与校验错误收集为 `SkillProblem`（不抛异常）；
- **`find_skill(environment, library, name) -> LoadedSkill | SkillProblem | None`**：
  - `name` 不符合名称规则时直接返回 `None`，不拼接路径（杜绝路径穿越）；
  - 按项目级 → 用户级顺序读取单个 `<name>/SKILL.md`，返回第一个 `LoadedSkill`；
  - 同路径去重时按用户级计；两级均无效时返回优先级更高者（项目级）的 `SkillProblem`；均不存在时返回 `None`。
  - 每次实时读盘：会话期间修改或新增的 `SKILL.md` 可立即按名称加载。

常见 `SkillProblem.message` 文案：`missing YAML frontmatter`、`invalid YAML frontmatter: ...`、`frontmatter must be a mapping`、`missing required field '...'`、`field '...' must be a string`、`name '...' does not match directory '...'`、`name must be lowercase letters, digits and single hyphens, at most 64 characters`、`description is empty`、`description exceeds 1024 characters`、`disable-model-invocation must be true or false`、`SKILL.md exceeds 64 KiB`、`body is empty`。

### 3.3 `SkillCatalogSource` 与预算

```python
CATALOG_BUDGET = 8000

class SkillCatalogSource:
    def __init__(self, environment: Environment, library: UserLibrary | None) -> None: ...
    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]: ...
```

- **内容格式**：仅列出 `model_invocable=True` 且按 `name` 排序的 skill，以 `<available-skills>` 包裹：
  ```text
  <available-skills>
  The following skills are available through the skill tool. When a task matches a skill's description, load the skill before starting the task.
  - code-review: Review changes ...
  </available-skills>
  ```
- **空列表**：没有可列出 skill 时返回空元组 `()`；扫描中遇到的 `problems` 逐条记录 `logger.warning`，不进入上下文；
- **预算截断**：列表行总字符上限为 `CATALOG_BUDGET = 8000`。放得下时原样输出；超出时按公式 `limit = (CATALOG_BUDGET - Σ(len(name) + 4) - (n - 1)) // n` 统一截断每条描述（超长处保留 `limit - 1` 字符加 `…`）；当 `limit < 20` 时仅输出 `- <name>`；
- **缓存稳定**：首次 `contribute()` 读取并缓存结果（异常或取消时不缓存），之后每次返回同一元组，确保系统提示前缀稳定以利于模型 prompt cache 命中。

### 3.4 装配与工具集成

- 装配根（`ello/assembly/build.py`）仅在 Agent 定义选择了 `skill` 工具时，通过 `SessionDeps.sources` 挂载 `SkillCatalogSource(environment, self.library)`；
- `skill` 工具通过 `ToolContext.env` 读取项目级 skill、通过 `ToolContext.library` 读取用户级 skill；调用失败统一返回 `ToolError`（B2101）。详细参数与返回见 [`skill` 工具](../tools/skill.md)。

## 4. 文件布局

```text
ello_agent/
├── frontmatter.py              # split_frontmatter（Agent 定义、Skill、Memory 共用）
├── library.py                  # UserLibrary 端口与 DirectoryLibrary 本机实现
├── skills/
│   ├── __init__.py             # 公共导出
│   ├── model.py                # SkillLevel、Skill、SkillProblem、SkillList、LoadedSkill
│   ├── loader.py               # list_skills、find_skill、scan_skills、load_skill、valid_skill_name
│   └── source.py               # SkillCatalogSource 与 CATALOG_BUDGET 渲染
└── tools/builtin/skill.py      # skill 内置工具
```

## 5. 不做

- 不执行 `SKILL.md` 正文中的内嵌 shell 命令，避免"加载说明"产生隐式副作用；
- 不支持会话内 catalog 热重载：保持系统提示前缀稳定，新增 skill 可直接按名称加载并在下次会话进入 catalog；
- 不支持 `allowed-tools`、`model`、`context: fork` 等修改运行状态的 frontmatter 字段，保持 Agent 生命周期内配置稳定；
- 不逐级收集子目录中的 `.ello/skills` 或其他工具专有目录。
