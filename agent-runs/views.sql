-- The agent run tables as DuckDB views. agent-runs derive writes this file
-- beside the tables it reads, so open DuckDB in that folder:
--
--   cd <data>/tables && duckdb -init views.sql
--
-- The column lists are derive.go's row types: change both together. Each is
-- given, not guessed, so a table with no rows yet still has its columns.

CREATE OR REPLACE VIEW archives AS SELECT * FROM read_json('archives.jsonl', format = 'newline_delimited', columns = {
  key: 'VARCHAR', bytes: 'BIGINT', used: 'BOOLEAN', session_id: 'VARCHAR', run_id: 'VARCHAR',
  reason: 'VARCHAR', harness: 'VARCHAR', repo: 'VARCHAR', source: 'VARCHAR',
  exported_at: 'TIMESTAMPTZ', received: 'TIMESTAMPTZ', exporter: 'VARCHAR', transcript: 'BOOLEAN', run: 'BOOLEAN', error: 'VARCHAR'});

CREATE OR REPLACE VIEW sessions AS SELECT * FROM read_json('sessions.jsonl', format = 'newline_delimited', columns = {
  session_id: 'VARCHAR', run_id: 'VARCHAR', label: 'VARCHAR', source: 'VARCHAR', repo: 'VARCHAR',
  folder: 'VARCHAR', git_branch: 'VARCHAR', claude_version: 'VARCHAR',
  first_at: 'TIMESTAMPTZ', last_at: 'TIMESTAMPTZ', user_messages: 'INTEGER',
  assistant_messages: 'INTEGER', subagents: 'INTEGER', skipped_lines: 'INTEGER', archive: 'VARCHAR'});

-- One row per API response, main session and subagents alike (agent is ''
-- for the main session).
CREATE OR REPLACE VIEW messages AS SELECT * FROM read_json('messages.jsonl', format = 'newline_delimited', columns = {
  session_id: 'VARCHAR', agent: 'VARCHAR', message_id: 'VARCHAR', request_id: 'VARCHAR',
  ts: 'TIMESTAMPTZ', model: 'VARCHAR', stop_reason: 'VARCHAR', service_tier: 'VARCHAR',
  input_tokens: 'BIGINT', output_tokens: 'BIGINT', cache_creation_input_tokens: 'BIGINT',
  cache_creation_5m_tokens: 'BIGINT', cache_creation_1h_tokens: 'BIGINT',
  cache_read_input_tokens: 'BIGINT', web_search_requests: 'BIGINT', web_fetch_requests: 'BIGINT',
  tool_uses: 'INTEGER', transcript_lines: 'INTEGER'});

CREATE OR REPLACE VIEW tool_calls AS SELECT * FROM read_json('tool_calls.jsonl', format = 'newline_delimited', columns = {
  session_id: 'VARCHAR', agent: 'VARCHAR', message_id: 'VARCHAR', tool_use_id: 'VARCHAR',
  ts: 'TIMESTAMPTZ', name: 'VARCHAR', subagent_type: 'VARCHAR', is_error: 'BOOLEAN'});

-- data is the event line with only its numbers, booleans and short id-like
-- strings: never a command, a message or a path.
CREATE OR REPLACE VIEW events AS SELECT * FROM read_json('events.jsonl', format = 'newline_delimited', columns = {
  run_id: 'VARCHAR', ts: 'TIMESTAMPTZ', event: 'VARCHAR', script: 'VARCHAR', harness: 'VARCHAR',
  file: 'VARCHAR', archive: 'VARCHAR', data: 'JSON'});

CREATE OR REPLACE VIEW runs AS SELECT * FROM read_json('runs.jsonl', format = 'newline_delimited', columns = {
  run_id: 'VARCHAR', label: 'VARCHAR', repo: 'VARCHAR', source: 'VARCHAR', harness: 'VARCHAR',
  first_at: 'TIMESTAMPTZ', last_at: 'TIMESTAMPTZ', events: 'INTEGER', sessions: 'INTEGER'});

-- Tokens per session and model, subagents included.
CREATE OR REPLACE VIEW session_tokens AS
SELECT s.session_id, s.label, s.run_id, m.model,
       count(*) AS responses,
       sum(m.input_tokens) AS input_tokens,
       sum(m.output_tokens) AS output_tokens,
       sum(m.cache_creation_input_tokens) AS cache_write_tokens,
       sum(m.cache_read_input_tokens) AS cache_read_tokens,
       min(m.ts) AS first_at, max(m.ts) AS last_at
FROM messages m JOIN sessions s USING (session_id)
GROUP BY ALL;

-- Tokens per label (labels.csv) and model: one row per run you named.
CREATE OR REPLACE VIEW label_tokens AS
SELECT coalesce(nullif(label, ''), '(unlabelled)') AS label, model,
       count(DISTINCT session_id) AS sessions,
       sum(responses) AS responses,
       sum(input_tokens) AS input_tokens,
       sum(output_tokens) AS output_tokens,
       sum(cache_write_tokens) AS cache_write_tokens,
       sum(cache_read_tokens) AS cache_read_tokens,
       min(first_at) AS first_at, max(last_at) AS last_at
FROM session_tokens
GROUP BY ALL
ORDER BY first_at;
