/**
 * Shell command, run with `bash -c` in the working directory
 */
export type Command = string;
/**
 * Run the command in the background and return a task_id; use bash_output to read its output
 */
export type RunInBackground = boolean;
/**
 * Timeout in seconds
 */
export type Timeout = number;
export type ExitCode = number;
export type Stderr = string;
export type Stdout = string;
/**
 * Close stdin after writing, sending EOF
 */
export type CloseStdin = boolean;
/**
 * Text written to the command's stdin before reading; include "\n" to send a line
 */
export type Stdin = string | null;
/**
 * ID returned by bash with run_in_background
 */
export type TaskId = string;
/**
 * Seconds to wait for new output when there is none yet
 */
export type Timeout1 = number;
export type ExitCode1 = number | null;
export type Output = string;
export type TaskId1 = string;
/**
 * Path of the file, absolute or relative to the working directory
 */
export type FilePath = string;
/**
 * Replacement text; must differ from old_string
 */
export type NewString = string;
/**
 * Exact text to replace, including whitespace and indentation
 */
export type OldString = string;
/**
 * Replace every occurrence; otherwise old_string must occur exactly once
 */
export type ReplaceAll = boolean;
export type Lines = string[];
export type NewLines = number;
export type NewStart = number;
export type OldLines = number;
export type OldStart = number;
export type Patch = DiffHunk[];
export type Path = string;
export type Replacements = number;
/**
 * Directory to search; defaults to the working directory
 */
export type Path1 = string | null;
/**
 * Glob pattern, e.g. `** /*.py` or `src/** /test_*.ts`
 */
export type Pattern = string;
export type Paths = string[];
export type Total = number;
/**
 * Lines after each match (content only)
 */
export type A = number | null;
/**
 * Lines before each match (content only)
 */
export type B = number | null;
/**
 * Lines before and after each match (content only)
 */
export type C = number | null;
/**
 * Case insensitive search
 */
export type I = boolean;
/**
 * Filter files by glob, e.g. `*.ts` or `*.{ts,tsx}`; separate several with commas
 */
export type Glob = string | null;
/**
 * Maximum entries to return: lines for content, files otherwise; 0 means no limit
 */
export type HeadLimit = number;
/**
 * Allow patterns to span lines; `.` also matches newlines
 */
export type Multiline = boolean;
/**
 * Skip this many entries, for paging
 */
export type Offset = number;
/**
 * File or directory to search; defaults to the working directory
 */
export type Path2 = string | null;
/**
 * Regular expression (Rust regex syntax, as used by ripgrep)
 */
export type Pattern1 = string;
/**
 * ripgrep file type, e.g. `py` or `rust`; faster than glob
 */
export type Type = string | null;
export type GrepOutput = GrepFilesOutput | GrepContentOutput | GrepCountOutput;
export type Mode = 'files_with_matches';
export type Offset1 = number;
export type Paths1 = string[];
export type Total1 = number;
export type Warning = string | null;
export type IsMatch = boolean;
export type Line = number;
export type Path3 = string;
export type Text = string;
export type Lines1 = GrepLine[];
export type Mode1 = 'content';
export type Offset2 = number;
export type Total2 = number;
export type Warning1 = string | null;
export type Count = number;
export type Path4 = string;
export type Counts = GrepCount[];
export type Mode2 = 'count';
export type Offset3 = number;
export type Total3 = number;
export type TotalMatches = number;
export type Warning2 = string | null;
/**
 * Revision from memory_read
 */
export type ExpectedRevision = string;
/**
 * Name of the memory to delete
 */
export type Name = string;
export type Name1 = string;
export type Operation = 'created' | 'updated' | 'deleted';
export type Revision = string | null;
/**
 * Name of the memory to read, for example "commit-prefix". Omit to list all memories.
 */
export type Name2 = string | null;
export type Kind = 'list' | 'topic';
export type File = string;
export type Message = string;
export type Revision1 = string | null;
export type Problems = MemoryProblem[];
export type Description = string;
export type Name3 = string;
export type Project = string | null;
export type Revision2 = string;
/**
 * 四类封闭分类；索引按这个顺序排列。
 */
export type MemoryType = 'user' | 'feedback' | 'project' | 'reference';
export type UpdatedAt = string;
export type Topics = MemoryTopic[];
/**
 * Revision from memory_read when updating; omit when creating
 */
export type ExpectedRevision1 = string | null;
/**
 * "project" to limit the memory to the current project, "global" otherwise
 */
export type Scope = 'global' | 'project';
export type Name4 = string;
export type Operation1 = 'created' | 'updated' | 'deleted';
export type Revision3 = string | null;
export type Unchanged = boolean;
/**
 * Path of the file, absolute or relative to the working directory
 */
export type FilePath1 = string;
/**
 * Maximum number of lines to return
 */
export type Limit = number;
/**
 * Line number to start reading from, starting at 1
 */
export type Offset4 = number;
export type MediaType = string | null;
export type NumLines = number;
export type Path5 = string;
export type Size = number;
export type StartLine = number;
export type TotalLines = number;
/**
 * Questions to ask, answered in order
 *
 * @minItems 1
 * @maxItems 3
 */
export type Questions =
  | [UserInputQuestion]
  | [UserInputQuestion, UserInputQuestion]
  | [UserInputQuestion, UserInputQuestion, UserInputQuestion];
/**
 * Very short topic label shown above the question, e.g. "Database" (at most 12 characters)
 */
export type Header = string;
/**
 * Allow choosing more than one option
 */
export type MultiSelect = boolean;
/**
 * 2-4 choices; empty for a free-text question
 *
 * @maxItems 4
 */
export type Options =
  | []
  | [UserInputOption]
  | [UserInputOption, UserInputOption]
  | [UserInputOption, UserInputOption, UserInputOption]
  | [UserInputOption, UserInputOption, UserInputOption, UserInputOption];
/**
 * What choosing this means or its trade-off, one sentence
 */
export type Description1 = string;
/**
 * Choice text shown to the user, 1-5 words
 */
export type Label = string;
/**
 * The full question, ending with a question mark
 */
export type Question = string;
export type Answers = string[][];
/**
 * Name of the skill, for example "commit-message"
 */
export type Skill = string;
/**
 * skill 的来源级别；同名时项目级覆盖用户级。
 */
export type SkillLevel = 'user' | 'project';
/**
 * ID returned when the background task was accepted
 */
export type TaskId2 = string;
/**
 * 后台任务生命周期；completed、failed、cancelled、uncertain 为终态。
 */
export type TaskStatus =
  'accepted' | 'running' | 'completed' | 'failed' | 'cancel_requested' | 'cancelled' | 'uncertain';
export type TaskId3 = string;
export type Content = string | null;
export type TaskId4 = string;
/**
 * The complete file content
 */
export type Content1 = string;
/**
 * Path of the file, absolute or relative to the working directory
 */
export type FilePath2 = string;
export type Created = boolean;
export type NumLines1 = number;
export type Patch1 = DiffHunk[] | null;
export type Path6 = string;

/**
 * 内置工具的参数（ToolCallPart.args）与输出（ToolReturnPart.metadata），按工具名索引。
 */
export interface BuiltinTools {
  bash: {
    input: BashArgs;
    output: BashOutput;
  };
  bash_output: {
    input: BashOutputArgs;
    output: ShellOutput;
  };
  edit: {
    input: EditArgs;
    output: EditOutput;
  };
  glob: {
    input: GlobArgs;
    output: GlobOutput;
  };
  grep: {
    input: GrepArgs;
    output: GrepOutput;
  };
  memory_delete: {
    input: MemoryDeleteArgs;
    output: MemoryChange;
  };
  memory_read: {
    input: MemoryReadArgs;
    output: MemoryReadOutput;
  };
  memory_write: {
    input: MemoryWriteArgs;
    output: MemoryWriteOutput;
  };
  read: {
    input: ReadArgs;
    output: ReadOutput;
  };
  request_user_input: {
    input: UserInputRequest;
    output: UserInputResult;
  };
  skill: {
    input: SkillArgs;
    output: SkillOutput;
  };
  task_cancel: {
    input: TaskIdArgs;
    output: TaskState;
  };
  task_status: {
    input: TaskIdArgs;
    output: TaskState;
  };
  task_wait: {
    input: TaskIdArgs;
    output: TaskWaitOutput;
  };
  write: {
    input: WriteArgs;
    output: WriteOutput;
  };
}
/**
 * bash 参数。
 */
export interface BashArgs {
  command: Command;
  run_in_background?: RunInBackground;
  timeout?: Timeout;
}
/**
 * 命令的两路输出（已按 MAX_OUTPUT_BYTES 截断，截断标记在文本中）与退出码。
 */
export interface BashOutput {
  exit_code: ExitCode;
  stderr: Stderr;
  stdout: Stdout;
}
/**
 * bash_output 参数。
 */
export interface BashOutputArgs {
  close_stdin?: CloseStdin;
  stdin?: Stdin;
  task_id: TaskId;
  timeout?: Timeout1;
}
/**
 * 一次读取的新输出（已截断，截断标记在文本中）与退出码；进程仍在运行时 exit_code 为 None。
 */
export interface ShellOutput {
  exit_code: ExitCode1;
  output: Output;
  task_id: TaskId1;
}
/**
 * edit 参数。
 */
export interface EditArgs {
  file_path: FilePath;
  new_string: NewString;
  old_string: OldString;
  replace_all?: ReplaceAll;
}
/**
 * 替换结果；`snippet` 是给模型的带行号新内容，不写入 metadata。
 */
export interface EditOutput {
  patch: Patch;
  path: Path;
  replacements: Replacements;
}
/**
 * unified diff 的一个 hunk；`lines` 的每行以 ` `、`-` 或 `+` 开头，起始行号从 1 开始。
 */
export interface DiffHunk {
  lines: Lines;
  new_lines: NewLines;
  new_start: NewStart;
  old_lines: OldLines;
  old_start: OldStart;
}
/**
 * glob 参数。
 */
export interface GlobArgs {
  path?: Path1;
  pattern: Pattern;
}
/**
 * 匹配的路径，最近修改的在前；`total > len(paths)` 表示已截断。
 */
export interface GlobOutput {
  paths: Paths;
  total: Total;
}
/**
 * grep 参数；名称与 Claude Code 对齐。
 */
export interface GrepArgs {
  '-A'?: A;
  '-B'?: B;
  '-C'?: C;
  '-i'?: I;
  glob?: Glob;
  head_limit?: HeadLimit;
  multiline?: Multiline;
  offset?: Offset;
  /**
   * `files_with_matches` lists files, `content` shows matching lines, `count` counts per file
   */
  output_mode?: 'files_with_matches' | 'content' | 'count';
  path?: Path2;
  pattern: Pattern1;
  type?: Type;
}
/**
 * 匹配的文件，最近修改的在前。
 */
export interface GrepFilesOutput {
  mode?: Mode;
  offset: Offset1;
  paths: Paths1;
  total: Total1;
  warning?: Warning;
}
/**
 * 匹配行及其上下文行。
 */
export interface GrepContentOutput {
  lines: Lines1;
  mode?: Mode1;
  offset: Offset2;
  total: Total2;
  warning?: Warning1;
}
/**
 * content 模式的一行：匹配行或上下文行；超过 500 个字符的行已截断。
 */
export interface GrepLine {
  is_match: IsMatch;
  line: Line;
  path: Path3;
  text: Text;
}
/**
 * 每个文件的匹配行数，按路径排序；`total_matches` 是全部文件的匹配行数之和。
 */
export interface GrepCountOutput {
  counts: Counts;
  mode?: Mode2;
  offset: Offset3;
  total: Total3;
  total_matches: TotalMatches;
  warning?: Warning2;
}
/**
 * count 模式中一个文件的匹配行数。
 */
export interface GrepCount {
  count: Count;
  path: Path4;
}
/**
 * memory_delete 参数。
 */
export interface MemoryDeleteArgs {
  expected_revision: ExpectedRevision;
  name: Name;
}
/**
 * 一次已提交的修改；`revision` 是修改后的 revision，删除时为 None。
 */
export interface MemoryChange {
  name: Name1;
  operation: Operation;
  revision: Revision;
}
/**
 * memory_read 参数。
 */
export interface MemoryReadArgs {
  name?: Name2;
}
/**
 * 列表时为全部可见条目，单条时为一个条目与它的正文；正文只用于模型文本。
 */
export interface MemoryReadOutput {
  kind: Kind;
  problems?: Problems;
  topics: Topics;
}
/**
 * 一个被跳过的无效文件；`revision` 用于覆盖修复或删除它，不是普通文件时为 None。
 */
export interface MemoryProblem {
  file: File;
  message: Message;
  revision: Revision1;
}
/**
 * 一个有效 topic 的元数据；正文由 `MemoryStore.read` 按需读取。
 */
export interface MemoryTopic {
  description: Description;
  name: Name3;
  project: Project;
  revision: Revision2;
  type: MemoryType;
  updated_at: UpdatedAt;
}
/**
 * memory_write 参数；字段规则与 topic 文件相同，违反时模型收到修正提示。
 */
export interface MemoryWriteArgs {
  /**
   * Full text of the memory
   */
  body: string;
  /**
   * One line shown in the memory index
   */
  description: string;
  expected_revision?: ExpectedRevision1;
  /**
   * Lowercase words joined by hyphens, for example "commit-prefix"
   */
  name: string;
  scope?: Scope;
  type: MemoryType;
}
/**
 * 已提交的修改；`unchanged` 表示写入的内容与当前文件相同。
 */
export interface MemoryWriteOutput {
  name: Name4;
  operation: Operation1;
  revision: Revision3;
  unchanged?: Unchanged;
}
/**
 * read 参数。
 */
export interface ReadArgs {
  file_path: FilePath1;
  limit?: Limit;
  offset?: Offset4;
}
/**
 * 读取到的行范围或图片；正文 `lines` 与图片字节 `image` 只用于模型内容，不写入 metadata。
 *
 * 图片输出的行范围均为 0，`media_type` 为图片类型；文本输出的 `media_type` 为 None。
 */
export interface ReadOutput {
  media_type?: MediaType;
  num_lines: NumLines;
  path: Path5;
  size?: Size;
  start_line: StartLine;
  total_lines: TotalLines;
}
/**
 * request_user_input 的参数：一到三道问题。
 */
export interface UserInputRequest {
  questions: Questions;
}
/**
 * 一道问题：选项为空时是文字题；选项题总是允许用户输入文字。
 */
export interface UserInputQuestion {
  header: Header;
  multi_select?: MultiSelect;
  options?: Options;
  question: Question;
}
/**
 * 一个选项；回答按 label 引用它。
 */
export interface UserInputOption {
  description?: Description1;
  label: Label;
}
/**
 * 工具输出：回答，加上只用于生成模型文本的问题。
 */
export interface UserInputResult {
  answers: Answers;
}
/**
 * skill 参数。
 */
export interface SkillArgs {
  skill: Skill;
}
/**
 * 加载到的 skill；目录与正文只用于模型文本，不写入 metadata。
 */
export interface SkillOutput {
  level: SkillLevel;
}
/**
 * 指定一个后台任务。
 */
export interface TaskIdArgs {
  task_id: TaskId2;
}
/**
 * 任务的当前状态。
 */
export interface TaskState {
  status: TaskStatus;
  task_id: TaskId3;
}
/**
 * 任务终态和结果正文；没有正文时为 None。
 */
export interface TaskWaitOutput {
  content: Content;
  status: TaskStatus;
  task_id: TaskId4;
}
/**
 * write 参数。
 */
export interface WriteArgs {
  content: Content1;
  file_path: FilePath2;
}
/**
 * 写入结果；覆盖已有文件时 `patch` 是相对旧内容的 diff，新建文件时为 None。
 */
export interface WriteOutput {
  created: Created;
  num_lines: NumLines1;
  patch: Patch1;
  path: Path6;
}
