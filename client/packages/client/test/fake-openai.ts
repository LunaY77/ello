import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';

/** 一次回复：文本，或一个工具调用。 */
export type Reply = { text: string } | { tool: string; args: Record<string, unknown> };

/**
 * 假 OpenAI chat completions 流式服务。按请求内容回答：带工具定义且最后一条是用户消息时取 onPrompt，
 * 其余（工具结果之后、标题生成）回答 "done"。
 */
export class FakeOpenAI {
  readonly requests: any[] = [];
  onPrompt: (text: string) => Reply = () => ({ text: 'done' });
  private server: Server | null = null;
  private port = 0;

  async start(): Promise<void> {
    this.server = createServer((request, response) => {
      const chunks: Buffer[] = [];
      request.on('data', (chunk: Buffer) => chunks.push(chunk));
      request.on('end', () => {
        const body = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        this.requests.push(body);
        const last = body.messages?.at(-1);
        const reply: Reply = body.tools?.length && last?.role === 'user' ? this.onPrompt(text(last.content)) : { text: 'done' };
        response.writeHead(200, { 'Content-Type': 'text/event-stream' });
        for (const chunk of chunksOf(reply)) response.write(`data: ${JSON.stringify(chunk)}\n\n`);
        response.end('data: [DONE]\n\n');
      });
    });
    await new Promise<void>((resolve) => this.server!.listen(0, '127.0.0.1', resolve));
    this.port = (this.server.address() as AddressInfo).port;
  }

  async stop(): Promise<void> {
    this.server?.closeAllConnections();
    await new Promise<void>((resolve) => this.server?.close(() => resolve()) ?? resolve());
  }

  /** 只含一个指向本服务的 openai/chat 档案的用户配置。 */
  config(): string {
    return (
      'primary_model = "fake"\n\n[models.fake]\nprotocol = "openai"\nendpoint = "chat"\n' +
      `api_model = "fake-model"\nbase_url = "http://127.0.0.1:${this.port}/v1"\napi_key = "sk-test"\n`
    );
  }
}

function text(content: unknown): string {
  if (typeof content === 'string') return content;
  return Array.isArray(content) ? content.map((part) => (typeof part?.text === 'string' ? part.text : '')).join('') : '';
}

function* chunksOf(reply: Reply) {
  const base = { id: 'chatcmpl-1', object: 'chat.completion.chunk', created: 0, model: 'fake-model' };
  const delta =
    'text' in reply
      ? { role: 'assistant', content: reply.text }
      : {
          role: 'assistant',
          tool_calls: [{ index: 0, id: 'call-1', type: 'function', function: { name: reply.tool, arguments: JSON.stringify(reply.args) } }],
        };
  yield { ...base, choices: [{ index: 0, delta, finish_reason: null }] };
  yield {
    ...base,
    choices: [{ index: 0, delta: {}, finish_reason: 'text' in reply ? 'stop' : 'tool_calls' }],
    usage: { prompt_tokens: 10, completion_tokens: 2, total_tokens: 12 },
  };
}
