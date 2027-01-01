package dbtool

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/eomecon/silphium/internal/driver"
)

// BuiltinSkillMarkdown is the packaged silphium-db skill. It teaches a chat
// or SDLC agent when to reach for db_list / db_query and how approval works.
const BuiltinSkillMarkdown = `---
name: silphium-db
description: Query business databases registered as CMDB database CIs through the silphium-db MCP tools (db_list, db_query). Reads run directly; writes and destructive statements wait for human approval.
---

# Silphium DB

Use these tools when the user asks about data in a business database that is
registered as a CMDB ` + "`database`" + ` configuration item.

## Tools

- ` + "`db_list`" + ` (` + "`q`" + `, ` + "`status`" + `, ` + "`limit`" + `): list CMDB database CIs with engine,
  target, database, username, whether a password secret is configured, and
  whether the CI is ready. An item with ` + "`ready=false`" + ` carries a ` + "`problem`" + ` — report it
  instead of retrying.
- ` + "`db_query`" + ` (` + "`ci`" + `, ` + "`sql`" + `, ` + "`timeout_sec`" + `): run exactly one statement against the
  database CI named by ` + "`ci`" + ` (for example ` + "`db:orders-prod`" + `).

## Rules

- One statement per call. Multiple statements or unparseable SQL are denied.
- Read-only statements (SELECT/SHOW/EXPLAIN, SurrealQL SELECT/INFO, read-only
  Redis commands) run immediately and need no approval.
- Write statements, destructive statements and anything the classifier cannot
  place wait for a human: the call blocks up to 5 minutes while the session is
  ` + "`waiting_approval`" + `. Tell the user the exact CI and statement first, then tell them
  to approve at ` + "`/ui/access`" + ` or with ` + "`silphium access approve <session_key>`" + `.
  Do NOT call ` + "`db_query`" + ` again while waiting — one call stays open until approved,
  rejected or timed out. The approval tools are intentionally not exposed to you.
- A rejection, timeout (` + "`kind: timeout`" + `) or denied policy means nothing ran; report the
  error and kind.
- Results are capped (1000 rows, 64 KiB per cell, truncated JSON flagged with
  ` + "`truncated=true`" + `). Add WHERE/LIMIT clauses instead of fetching whole tables.
- Passwords are never entered or shown through these tools; connection details
  and secrets come from the CMDB CI.

## Engine notes

- ` + "`database`" + ` attr: sqlite = file path, surrealdb = ` + "`ns/db`" + `, trino = ` + "`catalog/schema`" + `,
  redis = DB number (0–15), others = database name.
- Passwords are resolved from the CI's CMDB secret (` + "`cmdb_secret`" + `), never echoed back.
`

// BuiltinSkillDir ensures the packaged silphium-db skill exists under baseDir
// (normally ~/.silphium/skills) and returns its directory. Existing files are
// preserved so local edits survive upgrades.
func BuiltinSkillDir(baseDir string) (string, error) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return "", errors.New("技能目录不能为空")
	}
	dir := filepath.Join(baseDir, driver.SilphiumDBSkillKey)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "SKILL.md")
	if _, err := os.Stat(path); err == nil {
		return dir, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.WriteFile(path, []byte(BuiltinSkillMarkdown), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}
