# Skill

状态：已实现。§3.5 的装配规则在装配根 `Assembly` 的会话级 `sources` 中执行。

Skill 是一段按需加载的任务说明：一个目录里放一个带 YAML frontmatter 的 `SKILL.md`，可以附带脚本、模板和参考文档。所有可用 skill 的名称和描述常驻系统指令（skill catalog），模型判断任务匹配时调用 [`skill` 工具](../tools/skill.md)加载正文，再按正文指引读取同目录下的附属文件。做法沿用 Claude Code 的 Skill 机制和 Agent Skills 文件格式，用户已有的 skill 目录可以直接放进来使用。

## 1. 职责与边界

`agent/skills/` 拥有：

- skill 文件的发现、frontmatter 校验和两级覆盖规则；
- `list_skills`：列出一个执行环境下可用的 skill，供 catalog、T4 的 `skill.list` 和 L3 的 `$skill` 补全使用；
- `find_skill`：按名称定位并读取一个 skill，供 `skill` 工具使用；
- `SkillCatalogSource`：把 catalog 作为 系统指令 贡献给上下文。

`skill` 工具本身按"一个工具一个模块"放在 `agent/tools/builtin/skill.py`，只调用本包的公共函数。

不负责：

- 决定 source 和工具怎样装配进 Agent：由装配根负责（§3.5）；
- `$skill` 补全与输入框渲染（L3）、`skill.list` RPC（T4）；
- 文件变化的热重载、skill 市场或安装命令。

依赖的端口和函数：

- `Environment`：项目级 skill 经执行环境读取（`files.list`、`files.exists`、`files.get_info`、`files.read`）。模型之后读取附属文件也走同一个 Environment；
- `UserLibrary | None`：用户级 skill 的来源（`library.skills()`、`library.skill(name)`，[Agent 架构 §3](../design/agent.md)）；本机为 `DirectoryLibrary(ELLO_HOME)`，读取 `<root>/skills/`。catalog 经构造参数取得，工具经 `ToolContext.library` 取得；None 时只有项目级。两者用同一套扫描与解析函数（`scan_skills`、`load_skill`，对任意 `FileSystem`）；
- `ello_agent.context.git_root`：确定项目根（本包把它加入 `agent.context` 的导出）；
- `ello_agent.frontmatter.split_frontmatter`：与 Agent 定义加载器共用的 frontmatter 拆分（§7）。

`agent/skills/` 的唯一 Agent 内部调用方是 `agent/tools/builtin/skill.py`；`agent/api`、`agent/context`、`agent/loop` 不引用它。Agent 核心只把 `library` 转交给 `ToolContext`，不知道 skill 的存在。依赖方向为 `tools/builtin/skill.py → skills → context、environment`，不形成环。

## 2. Skill 文件

### 2.1 位置与覆盖

| 级别 | 目录 |
| --- | --- |
| 用户级 | `UserLibrary` 提供；本机 `DirectoryLibrary` 为 `<ELLO_HOME>/skills/<name>/SKILL.md`（本机缺省 `~/.ello`） |
| 项目级 | `<项目根>/.ello/skills/<name>/SKILL.md` |

- 用户级目录是 Server 路径，经 Environment 读取的前提是 Environment 与 Server 共享文件系统。本机和 claw profile 都使用 `LocalEnvironment`，满足这一点；远端 Environment 出现时再设计用户级 skill 的分发（D6 暂不做 sandbox）。
- 项目根是执行目录向上最近的含 `.git` 的目录；执行目录不在 git 仓库内时取执行目录本身（decision-log Q2，与项目指令、项目级配置一致）。只读项目根下的一个 `.ello/skills`，不逐级收集。
- 同名时项目级覆盖用户级。覆盖只发生在有效 skill 之间：项目级同名 skill 无效时，用户级那份仍然可用，无效项进入 `problems`。
- 项目级目录与用户级目录是同一路径时（例如执行目录就是用户主目录，项目根为 `~`，`~/.ello/skills` 同时满足两条规则），只按用户级扫描一次。
- `skills/` 下每个直接子目录（包括指向目录的符号链接）是一个候选；名称以 `.` 开头的条目跳过；子目录里没有 `SKILL.md` 的不是 skill，静默跳过。不递归查找更深层的 `SKILL.md`。

### 2.2 格式

```markdown
---
name: commit-message
description: Rules for writing commit messages in this repository. Use when creating a commit.
---
Every commit message must start with `[fixture]`, followed by a summary in the imperative mood.
```

| frontmatter 字段 | 类型 | 规则 | 消费方 |
| --- | --- | --- | --- |
| `name` | `str` | 必填；必须等于所在目录名；只含小写字母、数字和单个连字符（`^[a-z0-9]+(-[a-z0-9]+)*$`），不超过 64 个字符 | catalog、`skill` 工具、T4、L3 |
| `description` | `str` | 必填；连续空白（含换行）折叠为一个空格后非空，不超过 1024 个字符 | catalog、T4、L3 |
| `disable-model-invocation` | `bool` | 可选，缺省 `false`；为 `true` 时不进入 catalog，但仍可按名称加载（§4.2） | catalog、T4、L3 |

- 其他 frontmatter 字段（Claude Code 的 `allowed-tools`、`argument-hint`、`model`，Agent Skills 的 `license`、`metadata` 等）忽略，不报错。skill 文件在多个 Agent 工具之间共享，拒绝未知字段会让用户现有的 skill 无法使用。这一点与 Agent 定义文件的 `extra="forbid"` 不同，定义文件是 Ello 专有格式。
- 正文是 frontmatter 之后的全部内容，去掉首尾空白后不能为空。
- `SKILL.md` 超过 64 KiB 视为无效（`get_info` 先检查大小，不读入正文）。
- 文本按 UTF-8 解码，非法字节替换为 U+FFFD（Environment 的统一约定）。

## 3. 公共契约

`ello_agent.skills` 从 `__init__.py` 导出以下对象，其余都是私有实现。

### 3.1 数据类型

```python
class SkillLevel(StrEnum):
    USER = "user"
    PROJECT = "project"


class Skill(BaseModel):
    """一个有效的 skill；只含 frontmatter 信息，正文由 skill 工具按需读取。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str
    description: str             # 空白已折叠为单个空格
    path: Path                   # SKILL.md 的绝对路径
    level: SkillLevel
    model_invocable: bool        # frontmatter disable-model-invocation 取反


class SkillProblem(BaseModel):
    """一个被跳过的无效 skill。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: Path                   # 出问题的 SKILL.md 或 skills 目录
    message: str                 # 例如 "missing required field 'description'"


class SkillList(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")

    skills: tuple[Skill, ...]            # 覆盖后的有效 skill，按 name 排序
    problems: tuple[SkillProblem, ...]   # 按 path 排序
```

| 字段 | 消费方 |
| --- | --- |
| `Skill.name`、`description` | catalog、T4 `skill.list`、L3 `$skill` 补全 |
| `Skill.path` | `skill` 工具（模型文本中的目录）；T4/L3 展示来源 |
| `Skill.level` | `skill` 工具的结果摘要；T4/L3 展示来源 |
| `Skill.model_invocable` | catalog 过滤；L3 仍然补全 `false` 的 skill |
| `SkillList.problems` | catalog 写 warning 日志；T4/L3 向用户提示哪些 skill 没有生效 |

这些是领域模型，协议 `skill.list` 直接以 `SkillList` 作为结果（`path` 序列化为字符串），不另定义传输模型（[协议 v1](../protocol/README.md#skilllist)）。

### 3.2 列出和读取 skill

```python
async def list_skills(environment: Environment | None, library: UserLibrary | None) -> SkillList:
    """列出可用的 skill：用户级和项目级按 §2.1 合并，项目级覆盖同名的用户级；没有执行环境时只有用户级。

    每次调用都重新读取磁盘；无效的 skill 进入 problems，不抛异常。
    """
```

调用方：`SkillCatalogSource`（第一次 build 时）、`skill` 工具（找不到 skill 时列出可用名称）、T4 的 `skill.list`（L3 的 `$skill` 补全经它取得列表）。

```python
class LoadedSkill(BaseModel):
    """按名称读取到的 skill：frontmatter 信息加正文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    skill: Skill
    body: str                    # frontmatter 之后的正文，已去掉首尾空白


async def find_skill(
    environment: Environment | None, library: UserLibrary | None, name: str
) -> LoadedSkill | SkillProblem | None:
    """按 §4.2 的覆盖顺序读取名为 name 的 skill。

    两级都没有 `<name>/SKILL.md` 时返回 None；有但都无效时返回优先级最高的那份的问题。
    """
```

调用方：`skill` 工具。

### 3.3 Catalog source

```python
class SkillCatalogSource:
    """把可用 skill 列表作为一个 系统指令 贡献给上下文；第一次 build 时读取并缓存。"""

    def __init__(self, environment: Environment, library: UserLibrary | None) -> None: ...
    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]: ...
```

实现 `MessageSource`，是会话级 source：装配根在拿到会话的 Environment 之后构造，经 `create_agent(sources=)` 传入（decision-log Q10）。

### 3.4 `skill` 工具

`SkillTool` 是内置工具，放在 `agent/tools/builtin/skill.py` 并加入 `BUILTIN_TOOLS`，参数、输出和行为见 [skill 工具](../tools/skill.md)。它从 `ToolContext.env` 读取项目级 skill，从 `ToolContext.library` 读取用户级 skill。

为此 `ToolContext` 新增一个字段：

```python
@dataclass(frozen=True)
class ToolContext:
    ...
    library: UserLibrary | None = None   # 用户级数据；Agent 创建时从 AgentRuntime.library 填入
```

它和 Agent 读取用户级指令用的是同一个 `UserLibrary`。Agent 核心只是把它转交给工具，不知道 skill。

### 3.5 装配规则（由装配根执行）

- 会话的定义选择了 `skill` 工具时（按 `AgentDefaults` 补全后的 `tools` 判断），会话级 sources 包含 `SkillCatalogSource(environment, library)`；没有选择时不装配。模型拿不到工具，列表就没有用处，这与 Claude Code 对没有 Skill 工具的 Agent 跳过 listing 的做法一致；
- create 和 resume 都按这条规则构造，resume 时用恢复出的 Environment；
- 内置定义 `ello` 的 `tools` 加入 `skill`。

SDK 调用方直接 `create_agent` 而没有传入 `SkillCatalogSource` 时，`skill` 工具仍然可用，只是模型看不到列表；按名称调用时，找不到的名称会得到可用名称列表（[skill 工具](../tools/skill.md#错误)）。

`AgentDefinition` 不新增限制 skill 的字段。选择或不选择 `skill` 工具已经能决定一个 Agent 能不能使用 skill；"只允许部分 skill"目前没有调用方，在 `AgentDefinition` 的 docstring 中留 `TODO(M1)`，等 Multi-Agent 需要为子 Agent 限定 skill 时再加。

### 3.6 错误码与配置

- 不新增错误码。工具失败使用 `ToolError`（B2101）；列出 skill 时的单项问题进入 `problems`，不是错误。
- 不新增配置字段。catalog 预算、`SKILL.md` 大小上限是常量（§5.2、§2.2）；目录由装配根的 `UserLibrary` 与项目根决定。

## 4. 加载规则

### 4.1 `list_skills`

1. 两个来源：用户级 `library.skills()`（`library` 为 None 时没有），项目级 `(await git_root(env) or env.cwd) / ".ello" / "skills"`。项目级中与用户级路径相同的 skill（两者是同一个目录，例如在 ~ 下运行）只按用户级计。
2. 对每个目录调用 `files.list(dir, depth=1)`。目录不存在（`FileNotFoundError`）或不是目录（`NotADirectoryError`）时视为空；其他 `OSError` 记一条 `SkillProblem(path=dir)`，该级别视为空。
3. 对每个类型为目录或符号链接、且名称不以 `.` 开头的条目，检查 `<entry>/SKILL.md`：不存在或不是文件时跳过，不记问题。
4. 候选之间并发读取（`asyncio.gather`），结果与目录遍历顺序无关。每个候选按 §2.2 校验，失败记一条 `SkillProblem(path=<SKILL.md>)`，文案说明哪条规则不满足，例如：
   - `missing YAML frontmatter`
   - `invalid YAML frontmatter: <yaml 错误首行>`
   - `missing required field 'description'`
   - `name 'foo' does not match directory 'bar'`
   - `name must be lowercase letters, digits and single hyphens, at most 64 characters`
   - `description exceeds 1024 characters`
   - `disable-model-invocation must be true or false`
   - `SKILL.md exceeds 64 KiB`
   - `body is empty`
   - 读取时的 `OSError`：`str(exc)`
5. 合并：先放用户级有效 skill，再用项目级有效 skill 按名称覆盖；结果按 `name` 排序，`problems` 按 `path` 排序。

`list_skills` 不缓存，每次调用都重新读取。缓存属于调用方：catalog 在 Agent 生命周期内只读一次；T4 的 `skill.list` 每次请求都反映磁盘现状。

`OSError` 和校验失败之外的异常不捕获，由调用方的边界处理：catalog 中会让本次 build 失败，运行以 `InternalError` 结束；工具中由 ToolScheduler 按未知异常处理。

### 4.2 `find_skill`

`name` 不满足 §2.2 的名称规则时直接返回 None，不拼接路径（名称因此不能含 `/`、`..`）。之后不列出全部 skill，而是按覆盖顺序直接定位：先检查项目级 `<项目根>/.ello/skills/<name>/SKILL.md`，再检查用户级 `library.skill(name)`，取第一个有效的；两处是同一个文件时按用户级计。解析和校验与 §4.1 使用同一个私有函数，两条路径对"有效"的判定因此一致。项目级那份无效而用户级有效时，加载用户级那份，与 §2.1 的覆盖规则相同；两处都无效时返回项目级（优先级高的一方）的 `SkillProblem`；两处都没有 `SKILL.md` 时返回 None。

`find_skill` 每次调用都读取当前文件，不使用 catalog 的快照：会话中修改的 `SKILL.md` 下次加载即生效；会话中新增的 skill 不出现在 catalog 里，但可以按名称加载。

## 5. Catalog

### 5.1 内容

```text
<available-skills>
The following skills are available through the skill tool. When a task matches a skill's description, load the skill before starting the task.
- code-review: Review the changes since a fixed point (commit, branch, tag, or merge-base) along two axes: ...
- commit-message: Rules for writing commit messages in this repository. Use when creating a commit.
</available-skills>
```

- 只列出 `model_invocable` 的 skill，按 `name` 排序，每行 `- <name>: <description>`；
- 没有可列出的 skill 时不贡献任何内容；
- 贡献一个 系统指令，由 ContextManager 与其他系统指令合并（ADR-0006）；
- `problems` 在第一次读取时逐条写 `logger.warning`（`path` 与 `message`），不进入模型上下文。

使用规则（何时加载、如何读取附属文件）写在 `skill` 工具的描述里，不写在 catalog 中：工具描述是固定文本，catalog 只随 skill 集合变化，两者各自稳定。

### 5.2 预算

catalog 的列表行总长上限为 `CATALOG_BUDGET = 8000` 个字符（Claude Code 在无法取得上下文窗口时的缺省值，约 2k token）。

1. 全部完整描述放得下时原样输出；
2. 否则计算统一的描述上限 `limit = (CATALOG_BUDGET - Σ(len(name) + 4) - (n - 1)) // n`，每条描述超过 `limit` 时截到 `limit - 1` 个字符并追加 `…`；
3. `limit < 20` 时只输出名称（`- <name>`），所有 skill 仍然列出。

截断只由 skill 集合决定，同一集合总是得到逐字节相同的文本。描述在 frontmatter 校验时已限制为 1024 个字符，第 1 步不需要再做单条截断。

### 5.3 缓存友好

- **读取一次**：`SkillCatalogSource` 在第一次 `contribute` 时调用 `list_skills` 并缓存得到的 parts，之后每次返回同一个 tuple，不在每轮请求中产生 IO，与项目指令一致。缓存在对象上，不跨 Agent 共享；读取失败（异常）时不缓存，下一次 build 重试。
- **位置**：catalog 是系统指令的一部分，位于对话历史之前。整条系统指令由各 source 在 Agent 生命周期内固定的内容组成，Anthropic 的 `anthropic_cache_instructions` 和 OpenAI 的前缀缓存都能命中；compaction 的摘要请求和压缩后的视图也复用同一段系统指令（[Compaction](compaction.md)）。
- **工具定义固定**：`skill` 工具的描述和参数 schema 不包含 skill 列表，skill 集合变化不会改变工具定义（工具定义位于缓存前缀的最前面）。
- **变化生效点**：skill 集合的变化只在新建 Agent 时进入 catalog，也就是新会话，或 resume 重建 Agent 时。resume 后第一次请求的前缀可能因此变化，代价与 `AGENTS.md` 变化相同。

## 6. 行为规则

| 情况 | 结果 |
| --- | --- |
| 两级目录都不存在，或都没有 `SKILL.md` | `SkillList(skills=(), problems=())`；catalog 不贡献内容；工具对任何名称返回 `ToolError` |
| 执行目录不在 git 仓库内 | 项目根取执行目录，读取 `<cwd>/.ello/skills` |
| 执行目录位于子目录 | 项目根取 git 根，只读 `<git 根>/.ello/skills`；子目录下的 `.ello/skills` 不读取 |
| 项目级与用户级同名，都有效 | 使用项目级；用户级那份不出现在列表中，也不记问题 |
| 项目级同名的无效，用户级有效 | 使用用户级；项目级那份进入 `problems` |
| 同一级内两个目录解析到同一个真实目录（符号链接） | 两个名称不同，`name` 必须等于目录名，因此至多一个有效；另一个以名称不匹配进入 `problems` |
| frontmatter 缺失、YAML 非法、不是映射、必填字段缺失或类型不对 | 进入 `problems`（§4.1 的文案），不影响其他 skill |
| `SKILL.md` 过大或正文为空 | 进入 `problems` |
| 目录不可读（`PermissionError` 等） | 该级别记一条问题，视为空，另一个级别照常读取 |
| 没有 Environment 的 Agent | 装配根不装配 catalog；工具经 `ctx.env` 得到 `ToolError`（`This agent has no execution environment`） |
| `library` 为 None | 只有项目级 |
| 取消 | `list_skills` 与 `find_skill` 只做读取，没有需要回滚的状态；取消在 `await` 点传播。catalog 取消后不缓存，下一次 build 重读 |
| 并发 | catalog 由 ContextManager 在同一个 Agent 内顺序调用；多个 Agent 各自持有自己的 source 实例；工具 `read_only` 且 `concurrent_safe`，可与其他只读工具并发 |
| resume | 重新构造 `SkillCatalogSource`，读取磁盘现状；历史中已有的 skill 工具结果保持原样 |
| compaction | catalog 属于系统指令，每次 build 重新提供，压缩后仍然存在；已加载的 skill 正文位于被压缩的工具结果中，摘要保留其中的要求（摘要指令要求保留用户要求和关键上下文），需要原文时模型再次调用 `skill` |

## 7. 共用的 frontmatter 拆分

Agent 定义加载器（`agent/definition/loader.py`）已经实现了"`---` 包围的 YAML frontmatter + Markdown 正文"的拆分。本包把它提取为 `agent/frontmatter.py`：

```python
def split_frontmatter(text: str) -> tuple[dict[str, object], str]:
    """拆分 YAML frontmatter 与正文，返回映射和去掉首尾空白的正文。

    Raises:
        ValueError: 没有 frontmatter、YAML 非法或 frontmatter 不是映射。
    """
```

- 使用现有的正则 `\A---\r?\n(.*?)\r?\n---\r?\n?(.*)\Z` 和 `yaml.safe_load`；空 frontmatter 得到 `{}`；
- YAML 错误转成 `ValueError`（base-audit CLI-3 要求定义加载器同样这样做）；
- `agent/definition/loader.py` 的 `_parse` 改为调用它，行为不变：`prompt` 字段检查和 `AgentDefinition` 校验仍在 loader 中。

这是私有模块，不从 `ello_agent` 导出，调用方只有两个加载器。

## 8. 对 T1 的依赖

A5 不定义以下签名，按 T1 冻结的契约实现；T1 未合入前，A5 的 worker 用当前代码的等价物（括号中）开发，合入后改名。

| 依赖 | A5 的用法 | 当前等价物 |
| --- | --- | --- |
| `create_agent(..., sources=)`：会话级 MessageSource，注册在内置 source 之后（decision-log Q10） | 装配根传入 `SkillCatalogSource` | 测试中放进 `AgentRuntime.message_sources` |
| 装配根的 `Paths` 提供用户级目录（decision-log Q13） | 构造 `SkillCatalogSource(environment, paths.<用户级目录>)` | `ello_home()` |
| `AgentRuntime.library` | Agent 创建时填入 `ToolContext.library` | `AgentRuntime.home`、`user_dir` |
| 装配根构造会话 Agent 的位置（create 与 resume） | 执行 §3.5 的装配规则 | `Session.create` / `Session.resume` 中构造 `create_agent` 参数的位置 |
| `git_root` 从 `agent.context` 导出 | 确定项目根 | `ello_agent.context.sources.git_root` |

装配规则只在装配根里写一次。T1 如果把"定义选择了哪些工具"之外的信息（例如 profile）也用于决定 source，A5 的规则不变：catalog 只跟随 `skill` 工具。

对下游：

- 协议的 `skill.list` 调用 `list_skills(environment, library)`：有执行目录时按它构造 Environment，没有时传 None 只列用户级；结果直接是 `SkillList`（[协议 v1](../protocol/README.md#skilllist)）；
- TUI 的 `$skill` 补全消费 `skill.list`，补全列表包含 `model_invocable = false` 的 skill；选中后只在正文中插入 `$<name>` 文本，由模型调用 `skill` 工具加载（[TUI](tui.md) §13.3），本模块不提供输入侧的接口。

## 9. 文件布局

新增：

```text
python/packages/ello-agent/src/ello_agent/
├── frontmatter.py            # split_frontmatter（§7）
├── skills/
│   ├── __init__.py           # 导出 Skill、SkillLevel、SkillProblem、SkillList、LoadedSkill、
│   │                         #     list_skills、find_skill、SkillCatalogSource
│   ├── model.py              # 数据类型
│   ├── loader.py             # 目录定位、单个 SKILL.md 的解析与校验、list_skills、find_skill
│   └── source.py             # SkillCatalogSource 与 catalog 渲染、预算
└── tools/builtin/skill.py    # SkillTool、SkillArgs、SkillOutput
```

修改：

- `agent/definition/loader.py`：`_parse` 改用 `split_frontmatter`；
- `agent/definition/builtin/ello.md`：`tools` 加入 `skill`；提示词 "How to work" 一节补一句：任务匹配 catalog 中的 skill 时先加载它；
- `agent/definition/model.py`：`AgentDefinition` docstring 中加 `TODO(M1)`：按定义限定可用 skill；
- `agent/tools/base.py`：`ToolContext` 新增 `library`；
- `agent/tools/builtin/__init__.py`：`BUILTIN_TOOLS` 加入 `SkillTool()`，导出 `SkillArgs`、`SkillOutput`、`SkillTool`；
- `agent/api/agent.py`：构造 `ToolContext` 时填入用户级目录；
- `agent/context/__init__.py`：导出 `git_root`；
- `devtools/codegen.py`：`tools_sample` 加入 `skill` 的样例；`make schema` 重新生成 `api/schema/v1/tools.schema.json`、`api/fixtures/v1/tools.json` 和 TypeScript 类型；
- 装配根（T1 交付的位置）：§3.5 的装配规则。

删除：无。

受影响的现有测试：

- `tests/unit/agent/test_sources.py::test_builtin_ello_definition_selects_the_six_tools`：期望的工具列表加入 `skill`，测试名随之修改；
- `tests/unit/session/test_session.py` 中断言 resume 后 `definition.tools` 的用例：同上；
- `tests/unit/agent/tools/test_layout.py`：`skill.py` 进入工具模块集合后自动覆盖，无需修改。

## 10. 测试要点

离线测试位于 `tests/unit/agent/skills/`（loader、source）与 `tests/unit/agent/tools/`（工具），全部使用 `LocalEnvironment(tmp_path)` 和临时目录上的 `DirectoryLibrary`。

| 类别 | 可观察结果 |
| --- | --- |
| 正常 | 用户级与项目级各有 skill 时全部列出，按名称排序，`level` 正确；同名时项目级覆盖；catalog 文本与 §5.1 逐字节一致；`disable-model-invocation: true` 的 skill 在 `list_skills` 中存在、在 catalog 中不出现 |
| 正常 | 执行目录在 git 仓库子目录时读取 git 根下的 `.ello/skills`；执行目录不在 git 仓库内时读取执行目录下的 `.ello/skills` |
| 边界 | 两级目录都不存在：空列表、catalog 不贡献内容；`library=None`；项目级目录与用户级相同：同一份 skill 只出现一次、`level` 为 user |
| 边界 | 预算：刚好放下时不截断；超出时每条描述截断到同一长度并以 `…` 结尾；极端数量时只输出名称；同一集合两次渲染逐字节相同 |
| 边界 | 描述中的换行和连续空格折叠；未知 frontmatter 字段（`argument-hint`、`allowed-tools`）被忽略；符号链接指向的 skill 目录可以加载 |
| 非法输入 | 缺 frontmatter、YAML 非法、frontmatter 不是映射、缺 `name`、缺 `description`、`name` 与目录名不一致、`name` 含大写或下划线、描述超长、`disable-model-invocation` 不是布尔值、正文为空、文件超过 64 KiB：各自进入 `problems`，文案符合 §4.1，其他 skill 不受影响 |
| 非法输入 | 项目级同名 skill 无效时回退到用户级 |
| 下游失败 | `skills/` 目录不可读：该级别记一条问题，另一个级别照常；catalog 的 problems 写 warning 日志 |
| 取消 | catalog 第一次读取被取消后不缓存，下一次 `contribute` 重新读取并成功 |
| 缓存 | 同一 source 连续两次 `contribute` 返回同一个对象，第二次不访问文件系统（用计数的 Environment 包装验证）；第一次读取后新增的 skill 不出现在 catalog 中，但 `find_skill` 可以找到 |
| 集成 | 用 `ScriptedCompletion` 驱动一个选择了 `skill` 工具、带 `SkillCatalogSource` 的 Agent：第一次请求的系统指令包含 catalog；模型调用 `skill` 后下一次请求的工具结果包含正文和目录；再下一次请求的系统指令与第一次完全相同 |
| 共用拆分 | `split_frontmatter` 被定义加载器使用后，现有定义加载测试全部通过；YAML 错误以 `ValueError` 抛出 |

工具自身的测试要点见 [skill 工具](../tools/skill.md#测试要点)。

`make test-live` 验收（`tests/live/test_live_exec.py` 新增一条，沿用现有 fixture 仓库和临时 `ELLO_HOME`）：

- fixture 仓库中放 `.ello/skills/commit-message/SKILL.md`，并在仓库内 `git config user.name/user.email`，保证模型的 `git commit` 不因缺少身份失败，描述为 "Rules for writing git commit messages in this repository. Use whenever you create a commit."，正文要求提交信息以 `[fixture]` 开头；
- 通过 `ello -p --output-format stream-json` 让模型"修复失败的测试并提交"；提示词不提 skill；
- 断言：JSONL 中存在 `skill` 工具调用且参数为 `commit-message`；该调用在第一次 `git commit` 之前；`git log -1 --format=%s` 以 `[fixture]` 开头；测试通过。

## 11. 不做

- **`$ARGUMENTS` 替换与 `args` 参数**：参数替换属于用户显式调用 skill 的场景（L3 的 `$skill`），模型调用时可以直接在后续对话中带上上下文；等 L3 确定输入侧形态后再决定是否需要。
- **正文中的 `!` 命令预执行**：Claude Code 会在加载时执行正文里的 shell 片段。这会让"加载说明"产生副作用，模型需要时可以自己用 bash 运行。
- **`allowed-tools`、`model`、`effort`、`context: fork` 等改变运行状态的字段**：Agent 生命周期内工具和模型固定（agent.md §6.3），fork 执行依赖 M1。
- **热重载与增量公告**：catalog 在 Agent 生命周期内固定，这是 prompt cache 稳定的前提；新增 skill 可以按名称加载，下个会话进入 catalog。
- **按上下文窗口计算预算**：catalog 构造时不知道模型窗口，固定 8000 字符对 128k 以上的窗口都足够，也避免同一组 skill 在不同模型下得到不同文本。
- **compaction 后重新附加已加载的 skill 正文**：Claude Code 为此维护了每个 Agent 的已加载 skill 状态和单独的 token 预算；Ello 的摘要保留用户要求，模型可以再次调用 `skill`，出现真实问题后再加。
- **逐级收集子目录的 `.ello/skills`、`.claude/skills`、`.agents/skills`**：D11 只规定两个来源；多个来源会让覆盖规则变复杂，用户可以用符号链接复用其他目录的 skill。
- **Skill 搜索、相似名称推荐**：找不到时列出全部可用名称已经足够，skill 数量不大。
- **bundled（随包分发的）skill**：没有需要随包分发的 skill。
