package store

// HistorySchemaVersion versions the portable history contract independently of
// SQLite migrations and transport framing. Additive nullable fields allow old
// histories to be recovered without discarding fields from newer clients.
const HistorySchemaVersion = 1

var HistoryTables = []string{"sessions", "turns", "keyframes", "ops", "commits", "messages", "comments", "trails", "sync_updates", "context_snapshots"}

// LocalHistoryTables travel with exported bundles and database imports but
// are not uploaded by sync, whose server accepts only HistoryTables.
// Findings, eval results and shared evidence reach a team only through
// `trace evidence`, which shows what it sends. The versions of the findings
// come before the findings, so that an import does not add them once more.
var LocalHistoryTables = []string{"commit_rewrites", "evidence", "trail_findings", "trail_evals"}

// ImportTables lists every table a bundle or database import merges, in
// dependency order.
func ImportTables() []string {
	return append(append([]string(nil), HistoryTables...), LocalHistoryTables...)
}

var HistoryColumns = map[string][]string{
	"sessions":          {"id", "agent", "agent_sid", "worktree", "started_at", "ended_at", "forked_from", "source", "parent_session_id"},
	"turns":             {"id", "session_id", "seq", "prompt", "reasoning", "tool_calls", "files_read", "started_at", "ended_at", "tokens_in", "tokens_out", "cost_usd", "model", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "pricing_source"},
	"keyframes":         {"id", "turn_id", "seq", "manifest_hash", "git_head", "tag", "created_at"},
	"ops":               {"id", "turn_id", "session_id", "path", "kind", "start_line", "end_line", "before_hash", "after_hash", "source", "at", "detail", "actor", "parent_op_id"},
	"commits":           {"sha", "keyframe_id", "at", "patch_id", "rewrite_kind", "rewritten_from", "attribution"},
	"messages":          {"id", "session_id", "turn_id", "role", "content", "at"},
	"comments":          {"id", "file", "line", "body", "turn_id", "session_id", "at"},
	"trails":            {"id", "title", "kind", "base_step", "head_step", "created_at", "goal", "status", "updated_at"},
	"sync_updates":      {"id", "table_name", "row_id", "data"},
	"context_snapshots": {"id", "source_step", "created_at", "payload", "fingerprint"},
	"commit_rewrites":   {"id", "old_sha", "new_sha", "kind", "at"},
	"evidence":          {"signer", "id", "kind", "revision", "subject", "after", "at", "expires_at", "body", "source", "received_at"},
	"trail_findings":    {"trail_id", "finding_id", "severity", "summary", "file", "line", "status", "review_head", "review_repository", "review_pull_number", "addressed_head", "addressed_at", "rule", "agent", "closed_head", "reason"},
	"trail_evals":       {"id", "trail_id", "name", "status", "exit_code", "duration_ms", "command", "head", "step", "required", "created_at", "input_state", "results"},
}
