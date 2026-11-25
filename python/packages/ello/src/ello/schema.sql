CREATE TABLE sessions (
  id             TEXT PRIMARY KEY,          -- 会话 ID，也是会话记录文件名里的 id
  agent          TEXT NOT NULL,             -- 所属 Agent 的名字；门面是 'ello'
  harness        TEXT NOT NULL CHECK (harness IN ('native', 'claude-code')),
  parent_id      TEXT REFERENCES sessions(id),  -- 子会话的父会话；门面的会话为 NULL
  parent_call_id TEXT,                      -- 产生这个子会话的那次委派调用的 call_id
  timer_id       INTEGER REFERENCES timers(id), -- 日程触发产生的会话属于哪个日程
  title          TEXT,                      -- 不超过 80 个字符
  cwd            TEXT NOT NULL,             -- 绝对路径
  harness_ref    TEXT,                      -- 外部 Harness 自己的会话引用（Claude Code 的 session_id）
  raw_format     TEXT,                      -- 有原始记录时是 'claude-code/stream-json'
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL,             -- 最后一次写会话记录或改本行的时间
  CHECK ((parent_id IS NULL) = (parent_call_id IS NULL))
);
CREATE INDEX sessions_updated ON sessions(updated_at DESC);
CREATE INDEX sessions_parent  ON sessions(parent_id);
CREATE INDEX sessions_timer   ON sessions(timer_id);

CREATE TABLE routes (
  channel    TEXT PRIMARY KEY,              -- 目前只有 'feishu'
  session_id TEXT NOT NULL REFERENCES sessions(id),  -- 这个渠道的当前会话
  updated_at TEXT NOT NULL
);

CREATE TABLE events (
  id          INTEGER PRIMARY KEY,
  source      TEXT NOT NULL,                -- feishu | app | timer | delegation | approval
  external_id TEXT NOT NULL,                -- 来源侧的唯一 ID，规则见 §3
  kind        TEXT NOT NULL,                -- §3 的事件种类
  session_id  TEXT NOT NULL REFERENCES sessions(id),  -- 目标会话，写入时就确定
  payload     TEXT NOT NULL,                -- JSON，结构见 §3
  status      TEXT NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending', 'claimed', 'done', 'failed')),
  run_id      TEXT REFERENCES runs(id),     -- 领取它的运行
  attempts    INTEGER NOT NULL DEFAULT 0,   -- 因崩溃被退回 pending 的次数
  error       TEXT,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  UNIQUE (source, external_id)
);
CREATE INDEX events_pending ON events(status, session_id, id);

CREATE TABLE runs (
  id            TEXT PRIMARY KEY,
  session_id    TEXT NOT NULL REFERENCES sessions(id),
  agent         TEXT NOT NULL,
  harness       TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'running'
                CHECK (status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')),
  attempt       INTEGER NOT NULL DEFAULT 0,   -- 0 是第一次；崩溃后续跑依次是 1、2
  resumed_from  TEXT REFERENCES runs(id),     -- 续跑时指向被打断的那次运行
  harness_pid   INTEGER,                      -- 外部 Harness 的子进程 pid（§5.3）；原生为 NULL
  attended      INTEGER NOT NULL DEFAULT 0,   -- 交付的事件里有主人的消息时为 1（§8.4）
  error_code    TEXT,
  error_message TEXT,
  usage         TEXT,                         -- JSON，UsageTotals 的字段
  started_at    TEXT NOT NULL,
  ended_at      TEXT
);
CREATE INDEX runs_status  ON runs(status);
CREATE INDEX runs_session ON runs(session_id, started_at DESC);

CREATE TABLE timers (
  id            INTEGER PRIMARY KEY,
  kind          TEXT NOT NULL CHECK (kind IN ('followup', 'schedule')),
  name          TEXT,                      -- 日程的名字，列表和会话标题用；跟进可为空
  prompt        TEXT NOT NULL,             -- 到期时交给模型的话
  session_id    TEXT REFERENCES sessions(id),  -- 跟进：设定它的会话；日程：设定它的会话（只作出处）
  cron          TEXT,                      -- 日程的 5 段 cron；跟进为 NULL
  timezone      TEXT,                      -- 日程求值用的 IANA 时区；跟进为 NULL
  next_fire_at  TEXT,                      -- 下一次计划时刻（UTC）；done 和 cancelled 时为 NULL
  status        TEXT NOT NULL DEFAULT 'active'
                CHECK (status IN ('active', 'paused', 'done', 'cancelled')),
  created_by    TEXT NOT NULL CHECK (created_by IN ('agent', 'system')),  -- system 只有 dream
  last_fired_at TEXT,                      -- 最近一次写出事件时对应的计划时刻
  last_event_id INTEGER REFERENCES events(id),
  skipped       INTEGER NOT NULL DEFAULT 0, -- 因上一次还没处理完或错过太久而跳过的次数
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  CHECK ((kind = 'schedule') = (cron IS NOT NULL))
);
CREATE INDEX timers_due ON timers(status, next_fire_at);

CREATE TABLE outbox (
  id              INTEGER PRIMARY KEY,
  idem_key        TEXT NOT NULL UNIQUE,     -- 规则见 §2.6
  run_id          TEXT REFERENCES runs(id),
  session_id      TEXT NOT NULL REFERENCES sessions(id),
  kind            TEXT NOT NULL CHECK (kind IN ('reply', 'message', 'proactive', 'notice', 'approval')),
  channel         TEXT NOT NULL,            -- feishu | app
  text            TEXT NOT NULL,
  reply_to        TEXT,                     -- 渠道侧要回复的消息 ID（飞书 message_id）
  not_before      TEXT NOT NULL,            -- 安静时段顺延后的最早投递时间
  status          TEXT NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'sent', 'uncertain', 'dead', 'cancelled')),
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at TEXT NOT NULL,
  error           TEXT,
  created_at      TEXT NOT NULL,
  sent_at         TEXT,
  carried_to      TEXT REFERENCES sessions(id)  -- 主动消息被带进了哪个会话（§9.2）
);
CREATE INDEX outbox_due      ON outbox(status, next_attempt_at);

CREATE TABLE outbox_parts (                 -- 一行 outbox 拆成的分片，逐片记账（§2.6）
  outbox_id   INTEGER NOT NULL REFERENCES outbox(id),
  part        INTEGER NOT NULL,             -- 从 0 起
  text        TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending', 'sending', 'sent', 'uncertain', 'failed')),
  sending_at  TEXT,                         -- 这一串尝试里第一次发出请求的时间；重试不改，退回 pending 时清空
  external_id TEXT,                         -- 渠道返回的消息 ID
  sent_at     TEXT,
  PRIMARY KEY (outbox_id, part)
);
CREATE INDEX outbox_parts_external ON outbox_parts(external_id);

CREATE TABLE approvals (
  id          INTEGER PRIMARY KEY,
  session_id  TEXT NOT NULL REFERENCES sessions(id),
  run_id      TEXT NOT NULL REFERENCES runs(id),
  call_id     TEXT NOT NULL,
  tool        TEXT NOT NULL,
  arguments   TEXT NOT NULL,               -- 模型给出的参数 JSON，原样
  answer_mid TEXT,                         -- 飞书成功回答的消息 ID
  read_version TEXT,                       -- 本次覆盖目标被读取时的路径与修改时间（JSON），不含文件内容
  args_hash   TEXT NOT NULL,               -- sha256(tool + "\n" + arguments)
  summary     TEXT NOT NULL,               -- 给主人看的一句话
  status      TEXT NOT NULL DEFAULT 'pending'
              CHECK (status IN ('pending', 'allowed', 'denied', 'executing', 'executed', 'failed', 'uncertain')),
  decided_via TEXT,                        -- app | feishu
  result      TEXT,                        -- 执行结果，截到 8000 字符
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  UNIQUE (session_id, call_id)
);
CREATE UNIQUE INDEX approvals_answer_mid ON approvals(answer_mid) WHERE answer_mid IS NOT NULL;
CREATE INDEX approvals_status ON approvals(status);

CREATE TABLE changes (
  seq       INTEGER PRIMARY KEY AUTOINCREMENT,
  entity    TEXT NOT NULL CHECK (entity IN ('session', 'run', 'timer', 'outbox', 'approval', 'memory', 'models')),
  entity_id TEXT NOT NULL,
  at        TEXT NOT NULL
);
