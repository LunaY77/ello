# pyright: strict
"""Tracing Span 名称、事件名与属性键常量定义。

本模块仅包含纯字符串常量，不导入 opentelemetry.sdk。
"""

from __future__ import annotations

SPAN_LLM_REQUEST = "llm.request"
SPAN_HARNESS_RUN = "harness.run"
SPAN_HARNESS_TOOL = "harness.tool"
SPAN_WORKFLOW_RUN = "workflow.run"

EVENT_LLM_TTFT = "llm.first_token"
EVENT_MODEL_RETRY = "model.retry"
EVENT_CONTEXT_PRUNED = "context.pruned"
EVENT_APPROVAL_REQUESTED = "approval.requested"
EVENT_APPROVAL_ANSWERED = "approval.answered"
EVENT_MAILBOX_WAITING = "mailbox.waiting"
EVENT_MAILBOX_RESUMED = "mailbox.resumed"
EVENT_PROMPT_CACHE_BREAK = "prompt.cache_break"

ATTR_SESSION_ID = "session.id"
ATTR_ERROR_TYPE = "error.type"

ATTR_GEN_AI_OPERATION = "gen_ai.operation.name"
ATTR_GEN_AI_AGENT_NAME = "gen_ai.agent.name"
ATTR_GEN_AI_CONVERSATION_ID = "gen_ai.conversation.id"
ATTR_GEN_AI_REQUEST_MODEL = "gen_ai.request.model"
ATTR_GEN_AI_INPUT_TOKENS = "gen_ai.usage.input_tokens"
ATTR_GEN_AI_OUTPUT_TOKENS = "gen_ai.usage.output_tokens"
ATTR_GEN_AI_CACHED_TOKENS = "gen_ai.usage.cached_tokens"
ATTR_GEN_AI_CACHE_WRITE_TOKENS = "gen_ai.usage.cache_write_tokens"
ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS = "gen_ai.usage.cache_read.input_tokens"
ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS = "gen_ai.usage.cache_creation.input_tokens"
ATTR_GEN_AI_REASONING_TOKENS = "gen_ai.usage.reasoning_tokens"
ATTR_GEN_AI_TOOL_NAME = "gen_ai.tool.name"
ATTR_GEN_AI_TOOL_CALL_ID = "gen_ai.tool.call.id"
ATTR_GEN_AI_TOOL_ARGUMENTS = "gen_ai.tool.call.arguments"
ATTR_GEN_AI_TOOL_RESULT = "gen_ai.tool.call.result"

ATTR_ELLO_HARNESS = "ello.harness"
ATTR_ELLO_RUN_ID = "ello.run_id"
ATTR_ELLO_SESSION_ID = "ello.session_id"
ATTR_ELLO_BOT_ID = "ello.bot_id"
ATTR_ELLO_WORKFLOW_ID = "ello.workflow_id"
ATTR_ELLO_WORKFLOW_RUN_ID = "ello.workflow_run_id"
ATTR_ELLO_RUN_STATUS = "ello.run.status"
ATTR_ELLO_TOOL_OUTCOME = "ello.tool.outcome"
ATTR_ELLO_DURATION_MS = "ello.duration_ms"
ATTR_ELLO_CANCELLED = "ello.cancelled"

ATTR_LLM_DURATION_MS = "ello.llm.duration_ms"
ATTR_LLM_TTFT_MS = "ello.llm.ttft_ms"
ATTR_LLM_CACHE_HIT_RATIO = "ello.llm.cache_hit_ratio"
ATTR_LLM_COST_USD_EST = "ello.llm.cost_usd_est"
ATTR_LLM_CACHE_SAVINGS_USD_EST = "ello.llm.cache_savings_usd_est"
ATTR_LLM_RETRIES = "ello.llm.retries"
ATTR_LLM_STREAM_KIND = "ello.stream.kind"

ATTR_LANGFUSE_TAGS = "langfuse.trace.tags"
ATTR_LANGFUSE_TRACE_NAME = "langfuse.trace.name"
ATTR_LANGFUSE_SESSION_ID = "langfuse.session.id"
ATTR_LANGFUSE_OBSERVATION_TYPE = "langfuse.observation.type"
ATTR_LANGFUSE_COMPLETION_START_TIME = "langfuse.observation.completion_start_time"
ATTR_LANGFUSE_USAGE_DETAILS = "langfuse.observation.usage_details"
ATTR_LANGFUSE_COST_DETAILS = "langfuse.observation.cost_details"
ATTR_LANGFUSE_INPUT = "langfuse.observation.input"
ATTR_LANGFUSE_OUTPUT = "langfuse.observation.output"
ATTR_LANGFUSE_LEVEL = "langfuse.observation.level"
ATTR_LANGFUSE_TRACE_METADATA_PREFIX = "langfuse.trace.metadata."
ATTR_LANGFUSE_METADATA_BOT_ID = "langfuse.trace.metadata.bot_id"
ATTR_LANGFUSE_METADATA_HARNESS = "langfuse.trace.metadata.harness"
ATTR_LANGFUSE_METADATA_SWARM_ID = "langfuse.trace.metadata.swarm_id"
ATTR_LANGFUSE_METADATA_DISPATCH_ID = "langfuse.trace.metadata.dispatch_id"
ATTR_LANGFUSE_METADATA_WORKTREE_ID = "langfuse.trace.metadata.worktree_id"

__all__ = [
    "ATTR_ELLO_BOT_ID",
    "ATTR_ELLO_CANCELLED",
    "ATTR_ELLO_DURATION_MS",
    "ATTR_ELLO_HARNESS",
    "ATTR_ELLO_RUN_ID",
    "ATTR_ELLO_RUN_STATUS",
    "ATTR_ELLO_SESSION_ID",
    "ATTR_ELLO_TOOL_OUTCOME",
    "ATTR_ELLO_WORKFLOW_ID",
    "ATTR_ELLO_WORKFLOW_RUN_ID",
    "ATTR_ERROR_TYPE",
    "ATTR_GEN_AI_AGENT_NAME",
    "ATTR_GEN_AI_CACHED_TOKENS",
    "ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS",
    "ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS",
    "ATTR_GEN_AI_CACHE_WRITE_TOKENS",
    "ATTR_GEN_AI_CONVERSATION_ID",
    "ATTR_GEN_AI_INPUT_TOKENS",
    "ATTR_GEN_AI_OPERATION",
    "ATTR_GEN_AI_OUTPUT_TOKENS",
    "ATTR_GEN_AI_REASONING_TOKENS",
    "ATTR_GEN_AI_REQUEST_MODEL",
    "ATTR_GEN_AI_TOOL_ARGUMENTS",
    "ATTR_GEN_AI_TOOL_CALL_ID",
    "ATTR_GEN_AI_TOOL_NAME",
    "ATTR_GEN_AI_TOOL_RESULT",
    "ATTR_LANGFUSE_COMPLETION_START_TIME",
    "ATTR_LANGFUSE_COST_DETAILS",
    "ATTR_LANGFUSE_INPUT",
    "ATTR_LANGFUSE_LEVEL",
    "ATTR_LANGFUSE_METADATA_BOT_ID",
    "ATTR_LANGFUSE_METADATA_DISPATCH_ID",
    "ATTR_LANGFUSE_METADATA_HARNESS",
    "ATTR_LANGFUSE_METADATA_SWARM_ID",
    "ATTR_LANGFUSE_METADATA_WORKTREE_ID",
    "ATTR_LANGFUSE_OBSERVATION_TYPE",
    "ATTR_LANGFUSE_OUTPUT",
    "ATTR_LANGFUSE_SESSION_ID",
    "ATTR_LANGFUSE_TAGS",
    "ATTR_LANGFUSE_TRACE_METADATA_PREFIX",
    "ATTR_LANGFUSE_TRACE_NAME",
    "ATTR_LANGFUSE_USAGE_DETAILS",
    "ATTR_LLM_CACHE_HIT_RATIO",
    "ATTR_LLM_CACHE_SAVINGS_USD_EST",
    "ATTR_LLM_COST_USD_EST",
    "ATTR_LLM_DURATION_MS",
    "ATTR_LLM_RETRIES",
    "ATTR_LLM_STREAM_KIND",
    "ATTR_LLM_TTFT_MS",
    "ATTR_SESSION_ID",
    "EVENT_APPROVAL_ANSWERED",
    "EVENT_APPROVAL_REQUESTED",
    "EVENT_CONTEXT_PRUNED",
    "EVENT_LLM_TTFT",
    "EVENT_MAILBOX_RESUMED",
    "EVENT_MAILBOX_WAITING",
    "EVENT_MODEL_RETRY",
    "EVENT_PROMPT_CACHE_BREAK",
    "SPAN_HARNESS_RUN",
    "SPAN_HARNESS_TOOL",
    "SPAN_LLM_REQUEST",
    "SPAN_WORKFLOW_RUN",
]
