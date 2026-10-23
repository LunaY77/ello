import type {
  ChatCompletionAssistantMessage,
  ChatCompletionAssistantToolCall,
  ChatCompletionImageObject,
  ChatCompletionTextObject,
  ChatDeltaSchema,
  ChatRecord,
  UserInput,
} from '@ello/protocol';

/** 一条 assistant 消息（LiteLLM Chat 格式）；快照的 partial 与 live 响应也是这个形态。 */
export type AssistantChat = ChatCompletionAssistantMessage;
export type ToolCall = ChatCompletionAssistantToolCall;
export type ContentPart = ChatCompletionTextObject | ChatCompletionImageObject;

/**
 * 一条 assistant 消息按显示顺序拆成的片段：推理、正文、各个工具调用。Chat Completions 的消息里三者
 * 不交错，顺序固定；`index` 是片段在这个列表中的位置，流式增长时已有片段的位置不变。
 */
export type ResponsePart =
  | { kind: 'thinking'; text: string }
  | { kind: 'text'; text: string }
  | { kind: 'tool-call'; call: ToolCall };

/** 一个流式增量（LiteLLM `choices[0].delta`）。 */
export type ChatDelta = Partial<ChatDeltaSchema>;

/** 把一个流式增量合并进正在生成的 assistant 消息（OpenAI 流规则），与服务端 `apply_delta` 相同。 */
export function applyDelta(partial: AssistantChat | null, delta: ChatDelta): AssistantChat {
  const message: AssistantChat = partial ? { ...partial } : { role: 'assistant', content: null };
  if (typeof delta.content === 'string') message.content = (typeof message.content === 'string' ? message.content : '') + delta.content;
  if (typeof delta.reasoning_content === 'string') message.reasoning_content = (message.reasoning_content ?? '') + delta.reasoning_content;
  if (Array.isArray(delta.thinking_blocks) && delta.thinking_blocks.length) {
    const blocks = [...(message.thinking_blocks ?? [])];
    for (const block of delta.thinking_blocks) {
      const last = blocks[blocks.length - 1];
      if (last && last.type === 'thinking' && block.type === 'thinking' && !last.signature) {
        blocks[blocks.length - 1] = {
          ...last,
          thinking: (last.thinking ?? '') + (block.thinking ?? ''),
          ...(block.signature ? { signature: block.signature } : {}),
        };
      } else blocks.push({ ...block });
    }
    message.thinking_blocks = blocks;
  }
  if (Array.isArray(delta.tool_calls) && delta.tool_calls.length) {
    const calls = [...(message.tool_calls ?? [])];
    for (const chunk of delta.tool_calls) {
      const index = chunk.index ?? calls.length;
      while (calls.length <= index) calls.push({ id: '', type: 'function', function: { name: '', arguments: '' } });
      const call = calls[index]!;
      calls[index] = {
        ...call,
        id: call.id || chunk.id || '',
        function: {
          name: call.function.name || chunk.function?.name || '',
          arguments: (call.function.arguments ?? '') + (chunk.function?.arguments ?? ''),
        },
      };
    }
    message.tool_calls = calls;
  }
  return message;
}

/** assistant 消息的显示片段：推理（reasoning_content，没有时取 thinking 块的文本）、正文、工具调用。 */
export function responseParts(message: AssistantChat): ResponsePart[] {
  const parts: ResponsePart[] = [];
  const thinking = message.reasoning_content || thinkingText(message);
  if (thinking) parts.push({ kind: 'thinking', text: thinking });
  const text = contentText(message.content);
  if (text) parts.push({ kind: 'text', text });
  for (const call of message.tool_calls ?? []) parts.push({ kind: 'tool-call', call });
  return parts;
}

/** content（文本、内容块序列或 null）中的全部文本，按顺序以空行拼接；图片不计入。 */
export function contentText(content: unknown): string {
  if (typeof content === 'string') return content;
  if (!Array.isArray(content)) return '';
  return content
    .filter((part): part is ChatCompletionTextObject => typeof part === 'object' && part !== null && part.type === 'text')
    .map((part) => part.text)
    .join('\n\n');
}

/** 用户输入中的图片块个数。 */
export function imageCount(content: UserInput): number {
  return typeof content === 'string' ? 0 : content.filter((part) => part.type === 'image_url').length;
}

/** 工具调用的函数名。 */
export function callName(call: ToolCall): string {
  return call.function.name ?? '';
}

/** 一条 tool 消息的文本内容（图片不计入）。 */
export function resultText(result: ChatRecord): string {
  return contentText(result.chat.content);
}

function thinkingText(message: AssistantChat): string {
  return (message.thinking_blocks ?? [])
    .map((block) => (block.type === 'thinking' ? (block.thinking ?? '') : ''))
    .filter(Boolean)
    .join('\n\n');
}
