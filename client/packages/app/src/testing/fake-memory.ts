/**
 * 模拟服务里的记忆与指令（契约 §10.6）：版本检查、保留名、三种错误码、`problems`，与真实服务的行为一致。
 * 由 `FakeBackend` 持有并把 `/v1/memory*`、`/v1/instructions*` 交给它；只用 `import type`，Node 可以直接运行。
 */
import type {
  InstructionFile,
  InstructionKey,
  MemoryProblem,
  MemoryTopic,
} from '../lib/api/types';

interface Request {
  method: string;
  query: URLSearchParams;
  body: unknown;
}

const NAME = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const TYPES = ['user', 'feedback', 'project', 'reference'];
const INSTRUCTION_KEYS: InstructionKey[] = ['agents_md', 'ello_md'];

/** 服务的校验上限（`MAX_NAME`、`MAX_DESCRIPTION`、`MAX_BODY`、`MAX_TOPICS`）。 */
export const MEMORY_LIMITS = {
  name: 64,
  description: 120,
  body: 8000,
  topics: 120,
} as const;

function respond(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });
}

function fault(status: number, code: string, message: string): Response {
  return respond({ error: { code, message, details: {} } }, status);
}

/** 内容的版本：对整份内容取一个短哈希（真实服务取文件内容的 sha256 前 12 位）。 */
function revisionOf(text: string): string {
  let hash = 0xcbf29ce4;
  for (let index = 0; index < text.length; index += 1) {
    hash ^= text.charCodeAt(index);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return `${hash.toString(16).padStart(8, '0')}${text.length.toString(16).padStart(4, '0')}`;
}

function topicRevision(topic: {
  description: string;
  type: string;
  body: string;
}): string {
  return revisionOf(
    JSON.stringify([topic.description, topic.type, topic.body]),
  );
}

function validName(name: string): boolean {
  return (
    name.length <= MEMORY_LIMITS.name &&
    NAME.test(name) &&
    name.toLowerCase() !== 'memory'
  );
}

export class FakeMemory {
  /** 为假时 `GET /v1/memory` 返回 409 `B2306`（真实服务在 `memory.enabled = false` 时这样）。 */
  enabled = true;
  /** 新建超过它时返回 400 `B2304`。 */
  maxTopics: number = MEMORY_LIMITS.topics;
  readonly #topics = new Map<string, MemoryTopic>();
  #problems: MemoryProblem[] = [];
  readonly #instructions: Record<InstructionKey, InstructionFile> = {
    agents_md: { text: '', revision: null },
    ello_md: { text: '', revision: null },
  };
  readonly #stamp: () => string;
  readonly #touch: (id: string) => void;

  constructor(stamp: () => string, touch: (id: string) => void) {
    this.#stamp = stamp;
    this.#touch = touch;
  }

  // ---- 测试与脚本用的操作（等同于 App 之外有人改了文件） ----

  /** 放进一条记忆；返回它。 */
  seed(
    init: Partial<MemoryTopic> & { name: string },
    notify = true,
  ): MemoryTopic {
    const base = {
      description: init.description ?? `${init.name} 的说明`,
      type: init.type ?? 'user',
      body: init.body ?? `${init.name} 的正文`,
    };
    const topic: MemoryTopic = {
      ...base,
      name: init.name,
      revision: init.revision ?? topicRevision(base),
      updated_at: init.updated_at ?? this.#stamp(),
    };
    this.#topics.set(topic.name, topic);
    if (notify) this.#touch(topic.name);
    return { ...topic };
  }

  /** 改一条已有的记忆（外部编辑）；revision 随内容变。`notify` 为假时不发变化通知（模拟通知还没到）。 */
  edit(
    name: string,
    patch: Partial<Pick<MemoryTopic, 'description' | 'type' | 'body'>>,
    notify = true,
  ): MemoryTopic {
    const current = this.#topics.get(name);
    if (!current) throw new Error(`no memory ${name}`);
    const next = {
      description: patch.description ?? current.description,
      type: patch.type ?? current.type,
      body: patch.body ?? current.body,
    };
    return this.seed({ ...next, name }, notify);
  }

  /** 删掉一条记忆（外部删除）。 */
  remove(name: string): void {
    if (this.#topics.delete(name)) this.#touch(name);
  }

  /** 设置格式坏掉的文件列表。 */
  setProblems(problems: MemoryProblem[]): void {
    this.#problems = problems;
    this.#touch('memory');
  }

  /** 写指令文件（外部编辑）。 */
  setInstruction(key: InstructionKey, text: string): InstructionFile {
    const file = { text, revision: text ? revisionOf(text) : null };
    this.#instructions[key] = file;
    this.#touch(key);
    return { ...file };
  }

  topic(name: string): MemoryTopic | undefined {
    const topic = this.#topics.get(name);
    return topic && { ...topic };
  }

  topicNames(): string[] {
    return [...this.#topics.keys()];
  }

  instruction(key: InstructionKey): InstructionFile {
    return { ...this.#instructions[key] };
  }

  // ---- HTTP ----

  /** `parts` 是 `/v1` 之后按 `/` 拆开的路径：`['memory']`、`['memory', name]`、`['instructions', key]`。 */
  handle(request: Request, parts: string[]): Response {
    if (parts[0] === 'instructions')
      return this.#instructionsRoute(request, parts);
    if (!this.enabled) return fault(409, 'B2306', 'Memory is disabled');
    if (parts.length === 1) {
      if (request.method !== 'GET') return fault(404, 'A0007', 'Not found');
      const order = (type: string) => {
        const index = TYPES.indexOf(type);
        return index < 0 ? TYPES.length : index;
      };
      const topics = [...this.#topics.values()]
        .sort(
          (a, b) =>
            order(a.type) - order(b.type) || a.name.localeCompare(b.name),
        )
        .map(({ body: _body, ...summary }) => summary);
      return respond({ topics, problems: this.#problems });
    }
    const name = parts.slice(1).join('/');
    if (!validName(name))
      return fault(400, 'B2303', 'Invalid or reserved topic name');
    if (request.method === 'GET') {
      const topic = this.#topics.get(name);
      return topic
        ? respond(topic)
        : fault(404, 'B2301', `Memory ${name} does not exist`);
    }
    if (request.method === 'DELETE') return this.#delete(request, name);
    if (request.method === 'PUT') return this.#put(request, name);
    return fault(404, 'A0007', 'Not found');
  }

  #put(request: Request, name: string): Response {
    const body = request.body as Record<string, unknown> | null;
    if (!body || typeof body !== 'object')
      return fault(400, 'B2303', 'Invalid topic fields');
    const expected = body.expected_revision;
    if (expected !== null && typeof expected !== 'string')
      return fault(400, 'B2303', 'Invalid expected_revision');
    const keys = Object.keys(body).sort().join(',');
    if (keys !== 'body,description,expected_revision,type')
      return fault(400, 'B2303', 'Invalid topic fields');
    const { description, type, body: text } = body;
    if (
      typeof description !== 'string' ||
      typeof type !== 'string' ||
      typeof text !== 'string'
    )
      return fault(400, 'B2303', 'Invalid topic');
    const clean = {
      description: description.trim(),
      type,
      body: text.trim(),
    };
    if (
      !TYPES.includes(type) ||
      clean.description.length < 1 ||
      clean.description.length > MEMORY_LIMITS.description ||
      /[\r\n]/.test(clean.description) ||
      clean.body.length < 1 ||
      clean.body.length > MEMORY_LIMITS.body
    )
      return fault(400, 'B2303', 'Invalid topic');
    const current = this.#topics.get(name);
    // 同名的文件格式坏了（在 `problems` 里）也算已存在，与真实服务一致。
    const broken = this.#problems.some((item) => item.file === `${name}.md`);
    if (expected === null && (current || broken))
      return fault(409, 'B2302', `Memory ${name} already exists`);
    if (expected !== null && !current)
      return fault(409, 'B2302', `Memory ${name} no longer exists`);
    if (expected !== null && current && current.revision !== expected)
      return fault(409, 'B2302', `Memory ${name} has changed`);
    if (!current && this.#topics.size >= this.maxTopics)
      return fault(400, 'B2304', 'Memory is full');
    const revision = topicRevision(clean);
    if (current && current.revision === revision) return respond(current);
    const topic: MemoryTopic = {
      name,
      ...clean,
      revision,
      updated_at: this.#stamp(),
    };
    this.#topics.set(name, topic);
    this.#touch(name);
    return respond(topic);
  }

  #delete(request: Request, name: string): Response {
    const expected = request.query.get('expected_revision');
    if (expected === null)
      return fault(400, 'B2303', 'Missing expected_revision');
    const current = this.#topics.get(name);
    if (!current) return fault(404, 'B2301', `Memory ${name} does not exist`);
    if (current.revision !== expected)
      return fault(409, 'B2302', `Memory ${name} has changed`);
    this.#topics.delete(name);
    this.#touch(name);
    return new Response(null, { status: 204 });
  }

  #instructionsRoute(request: Request, parts: string[]): Response {
    if (parts.length === 1 && request.method === 'GET')
      return respond({
        agents_md: this.#instructions.agents_md,
        ello_md: this.#instructions.ello_md,
      });
    const key = parts[1] as InstructionKey | undefined;
    if (parts.length !== 2 || request.method !== 'PUT')
      return fault(404, 'A0007', 'Not found');
    if (!key || !INSTRUCTION_KEYS.includes(key))
      return fault(404, 'A0007', 'Unknown instruction file');
    const body = request.body as Record<string, unknown> | null;
    if (!body || typeof body !== 'object' || !('expected_revision' in body))
      return fault(400, 'B2303', 'Invalid expected_revision');
    const expected = body.expected_revision;
    if (expected !== null && typeof expected !== 'string')
      return fault(400, 'B2303', 'Invalid expected_revision');
    if (
      Object.keys(body).sort().join(',') !== 'expected_revision,text' ||
      typeof body.text !== 'string'
    )
      return fault(400, 'B2303', 'Invalid instruction fields');
    if (this.#instructions[key].revision !== expected)
      return fault(409, 'B2302', 'Instruction revision conflict');
    const file = {
      text: body.text,
      revision: body.text ? revisionOf(body.text) : revisionOf(''),
    };
    const changed = file.revision !== expected;
    this.#instructions[key] = file;
    if (changed) this.#touch(key);
    return respond(file);
  }
}
