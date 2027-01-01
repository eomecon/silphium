package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// ErrSDLCNotFound is returned when an SDLC row does not exist.
var ErrSDLCNotFound = errors.New("SDLC 记录不存在")

// ErrSDLCExists is returned when an SDLC row would violate a unique key.
var ErrSDLCExists = errors.New("SDLC 记录已存在")

func recordParam(id, table string) any {
	if strings.TrimSpace(id) == "" {
		return table + ":placeholder"
	}
	return id
}

func timeParam(t *time.Time) any {
	if t == nil {
		return time.Unix(0, 0).UTC()
	}
	return *t
}

func flexibleMap(m map[string]any) any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func ptrRecordID(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return recordID(id)
}

// ---- seeds ----------------------------------------------------------------

func (s *Store) EnsureSDLCSeeds(ctx context.Context, bots []sdlc.Bot, profile sdlc.DriverProfile, workflows []sdlc.Workflow) error {
	now := time.Now().UTC()
	for _, b := range bots {
		rows, err := list[sdlcBotRow](ctx, s.db, `SELECT id FROM bot WHERE key = $key LIMIT 1;`, map[string]any{"key": b.Key})
		if err != nil {
			return fmt.Errorf("查询 bot 失败: %w", err)
		}
		if len(rows) > 0 {
			continue
		}
		if _, err := list[sdlcBotRow](ctx, s.db, `
			CREATE bot SET key = $key, name = $name, role = $role, description = $description,
				system_prompt = $prompt, driver_profile_key = $profile, allowed_tools = $tools,
				enabled = $enabled, created_at = $now, updated_at = $now;`,
			map[string]any{
				"key": b.Key, "name": b.Name, "role": string(b.Role), "description": b.Description,
				"prompt": b.SystemPrompt, "profile": b.DriverProfileKey, "tools": b.AllowedTools,
				"enabled": b.Enabled, "now": now,
			}); err != nil {
			return fmt.Errorf("创建 bot %s 失败: %w", b.Key, err)
		}
	}

	rows, err := list[sdlcDriverProfileRow](ctx, s.db, `SELECT id FROM agent_driver_profile WHERE key = $key LIMIT 1;`, map[string]any{"key": profile.Key})
	if err != nil {
		return fmt.Errorf("查询 driver profile 失败: %w", err)
	}
	if len(rows) == 0 {
		if _, err := list[sdlcDriverProfileRow](ctx, s.db, `
			CREATE agent_driver_profile SET key = $key, name = $name, driver = $driver,
				model = $model, permission_mode = $mode, timeout_seconds = $timeout,
				created_at = $now, updated_at = $now;`,
			map[string]any{
				"key": profile.Key, "name": profile.Name, "driver": profile.Driver,
				"model": profile.Model, "mode": profile.PermissionMode,
				"timeout": profile.TimeoutSeconds, "now": time.Now().UTC(),
			}); err != nil {
			return fmt.Errorf("创建 driver profile %s 失败: %w", profile.Key, err)
		}
	}

	for _, wf := range workflows {
		rows, err := list[sdlcWorkflowTemplateRow](ctx, s.db, `SELECT id FROM workflow_template WHERE key = $key LIMIT 1;`, map[string]any{"key": wf.Key})
		if err != nil {
			return fmt.Errorf("查询 workflow template 失败: %w", err)
		}
		if len(rows) > 0 {
			continue
		}
		payload, err := structMap(wf)
		if err != nil {
			return fmt.Errorf("编码 workflow %s 失败: %w", wf.Key, err)
		}
		now := time.Now().UTC()
		if _, err := list[sdlcWorkflowTemplateRow](ctx, s.db, `
			CREATE workflow_template SET key = $key, name = $name, description = $description,
				type = $type, version = $version, workflow = $workflow,
				created_at = $now, updated_at = $now;`,
			map[string]any{
				"key": wf.Key, "name": wf.Name, "description": wf.Description,
				"type": wf.Type, "version": wf.Version, "workflow": payload, "now": now,
			}); err != nil {
			return fmt.Errorf("创建 workflow template %s 失败: %w", wf.Key, err)
		}
	}
	return nil
}

func structMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) SDLCBots(ctx context.Context) ([]sdlc.Bot, error) {
	rows, err := list[sdlcBotRow](ctx, s.db, `SELECT * FROM bot ORDER BY key;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Bot, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.bot())
	}
	return out, nil
}

func (s *Store) SDLCBot(ctx context.Context, key string) (sdlc.Bot, error) {
	rows, err := list[sdlcBotRow](ctx, s.db, `SELECT * FROM bot WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return sdlc.Bot{}, err
	}
	if len(rows) == 0 {
		return sdlc.Bot{}, ErrSDLCNotFound
	}
	return rows[0].bot(), nil
}

func (s *Store) CreateBot(ctx context.Context, b sdlc.Bot) (sdlc.Bot, error) {
	existing, err := list[sdlcBotRow](ctx, s.db, `SELECT id FROM bot WHERE key = $key LIMIT 1;`, map[string]any{"key": b.Key})
	if err != nil {
		return sdlc.Bot{}, err
	}
	if len(existing) > 0 {
		return sdlc.Bot{}, ErrSDLCExists
	}
	now := time.Now().UTC()
	tools := b.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	skillKeys := b.SkillKeys
	if skillKeys == nil {
		skillKeys = []string{}
	}
	rows, err := list[sdlcBotRow](ctx, s.db, `
		CREATE bot SET key = $key, name = $name, role = $role, description = $description,
			system_prompt = $prompt, driver_profile_key = $profile, allowed_tools = $tools,
			skill_keys = $skill_keys, enabled = $enabled, created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": b.Key, "name": b.Name, "role": string(b.Role), "description": b.Description,
			"prompt": b.SystemPrompt, "profile": b.DriverProfileKey, "tools": tools,
			"skill_keys": skillKeys, "enabled": b.Enabled, "now": now,
		})
	if err != nil {
		return sdlc.Bot{}, fmt.Errorf("创建 bot 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Bot{}, fmt.Errorf("创建 bot 没有返回记录")
	}
	return rows[0].bot(), nil
}

func (s *Store) UpdateBot(ctx context.Context, b sdlc.Bot) (sdlc.Bot, error) {
	rows, err := list[sdlcBotRow](ctx, s.db, `SELECT id FROM bot WHERE key = $key LIMIT 1;`, map[string]any{"key": b.Key})
	if err != nil {
		return sdlc.Bot{}, err
	}
	if len(rows) == 0 {
		return sdlc.Bot{}, ErrSDLCNotFound
	}
	tools := b.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	skillKeys := b.SkillKeys
	if skillKeys == nil {
		skillKeys = []string{}
	}
	rows, err = list[sdlcBotRow](ctx, s.db, `
		UPDATE type::record($id) SET name = $name, role = $role, description = $description,
			system_prompt = $prompt, driver_profile_key = $profile, allowed_tools = $tools,
			skill_keys = $skill_keys, enabled = $enabled, updated_at = $now RETURN AFTER;`,
		map[string]any{
			"id": recordParam(recordID(rows[0].ID), "bot"), "name": b.Name, "role": string(b.Role),
			"description": b.Description, "prompt": b.SystemPrompt, "profile": b.DriverProfileKey,
			"tools": tools, "skill_keys": skillKeys, "enabled": b.Enabled, "now": time.Now().UTC(),
		})
	if err != nil {
		return sdlc.Bot{}, fmt.Errorf("更新 bot 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Bot{}, ErrSDLCNotFound
	}
	return rows[0].bot(), nil
}

func (s *Store) DeleteBot(ctx context.Context, key string) error {
	rows, err := list[sdlcBotRow](ctx, s.db, `SELECT id FROM bot WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSDLCNotFound
	}
	deleted, err := list[sdlcBotRow](ctx, s.db,
		`DELETE type::record($id) RETURN BEFORE;`,
		map[string]any{"id": recordParam(recordID(rows[0].ID), "bot")})
	if err != nil {
		return fmt.Errorf("删除 bot 失败: %w", err)
	}
	if len(deleted) == 0 {
		return ErrSDLCNotFound
	}
	return nil
}

func (s *Store) SDLCSkills(ctx context.Context) ([]sdlc.Skill, error) {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT * FROM skill ORDER BY key;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Skill, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.skill())
	}
	return out, nil
}

func (s *Store) SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error) {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT * FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return sdlc.Skill{}, err
	}
	if len(rows) == 0 {
		return sdlc.Skill{}, ErrSDLCNotFound
	}
	return rows[0].skill(), nil
}

func (s *Store) UpsertSkill(ctx context.Context, sk sdlc.Skill) (sdlc.Skill, error) {
	existing, err := list[sdlcSkillRow](ctx, s.db, `SELECT id FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": sk.Key})
	if err != nil {
		return sdlc.Skill{}, err
	}
	now := time.Now().UTC()
	if len(existing) > 0 {
		rows, err := list[sdlcSkillRow](ctx, s.db, `
			UPDATE type::record($id) SET name = $name, description = $description,
				path = $path, source = $source, source_path = $source_path,
				updated_at = $now RETURN AFTER;`,
			map[string]any{
				"id": recordParam(recordID(existing[0].ID), "skill"), "name": sk.Name,
				"description": sk.Description, "path": sk.Path, "source": sk.Source,
				"source_path": sk.SourcePath, "now": now,
			})
		if err != nil {
			return sdlc.Skill{}, fmt.Errorf("更新 skill 失败: %w", err)
		}
		if len(rows) == 0 {
			return sdlc.Skill{}, ErrSDLCNotFound
		}
		return rows[0].skill(), nil
	}
	rows, err := list[sdlcSkillRow](ctx, s.db, `
		CREATE skill SET key = $key, name = $name, description = $description,
			path = $path, source = $source, source_path = $source_path,
			created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": sk.Key, "name": sk.Name, "description": sk.Description,
			"path": sk.Path, "source": sk.Source, "source_path": sk.SourcePath, "now": now,
		})
	if err != nil {
		return sdlc.Skill{}, fmt.Errorf("创建 skill 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Skill{}, fmt.Errorf("创建 skill 没有返回记录")
	}
	return rows[0].skill(), nil
}

// EnsureBuiltinKBSkill registers the packaged silphium-kb skill when no row
// with that key exists. Existing rows are preserved so local edits survive.
func (s *Store) EnsureBuiltinKBSkill(ctx context.Context, dir string) error {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT id FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-kb"})
	if err != nil {
		return fmt.Errorf("查询技能失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	_, err = s.UpsertSkill(ctx, sdlc.Skill{
		Key:         "silphium-kb",
		Name:        "Silphium Knowledge Base",
		Description: "检索、引用、记录并治理 Silphium 内置知识库（silphium-kb MCP）",
		Path:        dir,
		Source:      "builtin",
		SourcePath:  "builtin:silphium-kb",
	})
	return err
}

// EnsureBuiltinRepoSkill registers the packaged silphium-repo skill when no
// row with that key exists. Existing rows are preserved so local edits survive.
func (s *Store) EnsureBuiltinRepoSkill(ctx context.Context, dir string) error {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT id FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-repo"})
	if err != nil {
		return fmt.Errorf("查询技能失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	_, err = s.UpsertSkill(ctx, sdlc.Skill{
		Key:         "silphium-repo",
		Name:        "Silphium Repo Map",
		Description: "只读仓库地图与符号查询（repo_map / repo_outline / repo_search_symbol）",
		Path:        dir,
		Source:      "builtin",
		SourcePath:  "builtin:silphium-repo",
	})
	return err
}

// EnsureBuiltinDBSkill registers the packaged silphium-db skill when no row
// with that key exists. Existing rows are preserved so local edits survive.
func (s *Store) EnsureBuiltinDBSkill(ctx context.Context, dir string) error {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT id FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-db"})
	if err != nil {
		return fmt.Errorf("查询技能失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	_, err = s.UpsertSkill(ctx, sdlc.Skill{
		Key:         "silphium-db",
		Name:        "Silphium DB",
		Description: "按 CMDB database CI 查询业务数据库（db_list / db_query；写与破坏需人工审批）",
		Path:        dir,
		Source:      "builtin",
		SourcePath:  "builtin:silphium-db",
	})
	return err
}

func (s *Store) DeleteSkill(ctx context.Context, key string) error {
	rows, err := list[sdlcSkillRow](ctx, s.db, `SELECT id FROM skill WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSDLCNotFound
	}
	deleted, err := list[sdlcSkillRow](ctx, s.db,
		`DELETE type::record($id) RETURN BEFORE;`,
		map[string]any{"id": recordParam(recordID(rows[0].ID), "skill")})
	if err != nil {
		return fmt.Errorf("删除 skill 失败: %w", err)
	}
	if len(deleted) == 0 {
		return ErrSDLCNotFound
	}
	return nil
}

func (s *Store) MCPServers(ctx context.Context) ([]sdlc.MCPServer, error) {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT * FROM mcp_server ORDER BY key;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.MCPServer, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.server())
	}
	return out, nil
}

func (s *Store) MCPServer(ctx context.Context, key string) (sdlc.MCPServer, error) {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT * FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	if len(rows) == 0 {
		return sdlc.MCPServer{}, ErrSDLCNotFound
	}
	return rows[0].server(), nil
}

// EnsureBuiltinKBMCPServer registers the built-in silphium-kb MCP server when
// no row with that key exists. Existing rows (possibly hand-edited) are left
// untouched; failures are returned for the caller to report.
func (s *Store) EnsureBuiltinKBMCPServer(ctx context.Context, command string) error {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT id FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-kb"})
	if err != nil {
		return fmt.Errorf("查询 MCP 服务失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	now := time.Now().UTC()
	rows, err = list[sdlcMCPServerRow](ctx, s.db, `
		CREATE mcp_server SET key = $key, name = $name, description = $description,
			transport = $transport, command = $command, args = $args, url = $url,
			env = $env, headers = $headers, enabled = $enabled,
			created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": "silphium-kb", "name": "Silphium Knowledge Base",
			"description": "Silphium 内置知识库治理服务（搜索、候选、入册、改写、合并、遗忘、审计）",
			"transport":   "stdio", "command": command, "args": []string{"mcp", "kb"},
			"url": "", "env": map[string]string{}, "headers": map[string]string{},
			"enabled": true, "now": now,
		})
	if err != nil {
		return fmt.Errorf("注册内置 MCP 服务失败: %w", err)
	}
	if len(rows) == 0 {
		return fmt.Errorf("注册内置 MCP 服务没有返回记录")
	}
	return nil
}

// EnsureBuiltinRepoMCPServer registers the built-in silphium-repo MCP server
// (read-only repo map and symbol lookup) when no row with that key exists.
// Existing rows are left untouched.
func (s *Store) EnsureBuiltinRepoMCPServer(ctx context.Context, command string) error {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT id FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-repo"})
	if err != nil {
		return fmt.Errorf("查询 MCP 服务失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	now := time.Now().UTC()
	rows, err = list[sdlcMCPServerRow](ctx, s.db, `
		CREATE mcp_server SET key = $key, name = $name, description = $description,
			transport = $transport, command = $command, args = $args, url = $url,
			env = $env, headers = $headers, enabled = $enabled,
			created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": "silphium-repo", "name": "Silphium Repo Map",
			"description": "Silphium 内置仓库地图与符号查询（只读）：repo_map / repo_outline / repo_search_symbol",
			"transport":   "stdio", "command": command, "args": []string{"mcp", "repo"},
			"url": "", "env": map[string]string{}, "headers": map[string]string{},
			"enabled": true, "now": now,
		})
	if err != nil {
		return fmt.Errorf("注册内置 MCP 服务失败: %w", err)
	}
	if len(rows) == 0 {
		return fmt.Errorf("注册内置 MCP 服务没有返回记录")
	}
	return nil
}

// EnsureBuiltinDBMCPServer registers the built-in silphium-db MCP server
// (CMDB database listing and single-statement query) when no row with that
// key exists. Existing rows are left untouched.
func (s *Store) EnsureBuiltinDBMCPServer(ctx context.Context, command string) error {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT id FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": "silphium-db"})
	if err != nil {
		return fmt.Errorf("查询 MCP 服务失败: %w", err)
	}
	if len(rows) > 0 {
		return nil
	}
	now := time.Now().UTC()
	rows, err = list[sdlcMCPServerRow](ctx, s.db, `
		CREATE mcp_server SET key = $key, name = $name, description = $description,
			transport = $transport, command = $command, args = $args, url = $url,
			env = $env, headers = $headers, enabled = $enabled,
			created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": "silphium-db", "name": "Silphium DB",
			"description": "Silphium 内置数据库查询：按 CMDB database CI 列出目标并执行单条语句（db_list / db_query）",
			"transport":   "stdio", "command": command, "args": []string{"mcp", "db"},
			"url": "", "env": map[string]string{}, "headers": map[string]string{},
			"enabled": true, "now": now,
		})
	if err != nil {
		return fmt.Errorf("注册内置 MCP 服务失败: %w", err)
	}
	if len(rows) == 0 {
		return fmt.Errorf("注册内置 MCP 服务没有返回记录")
	}
	return nil
}

func (s *Store) UpsertMCPServer(ctx context.Context, m sdlc.MCPServer) (sdlc.MCPServer, error) {
	existing, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT id FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": m.Key})
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	args := m.Args
	if args == nil {
		args = []string{}
	}
	env := m.Env
	if env == nil {
		env = map[string]string{}
	}
	headers := m.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	now := time.Now().UTC()
	if len(existing) > 0 {
		rows, err := list[sdlcMCPServerRow](ctx, s.db, `
			UPDATE type::record($id) SET name = $name, description = $description,
				transport = $transport, command = $command, args = $args, url = $url,
				env = $env, headers = $headers, enabled = $enabled,
				updated_at = $now RETURN AFTER;`,
			map[string]any{
				"id": recordParam(recordID(existing[0].ID), "mcp_server"), "name": m.Name,
				"description": m.Description, "transport": m.Transport, "command": m.Command,
				"args": args, "url": m.URL, "env": env, "headers": headers,
				"enabled": m.Enabled, "now": now,
			})
		if err != nil {
			return sdlc.MCPServer{}, fmt.Errorf("更新 MCP 服务失败: %w", err)
		}
		if len(rows) == 0 {
			return sdlc.MCPServer{}, ErrSDLCNotFound
		}
		return rows[0].server(), nil
	}
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `
		CREATE mcp_server SET key = $key, name = $name, description = $description,
			transport = $transport, command = $command, args = $args, url = $url,
			env = $env, headers = $headers, enabled = $enabled,
			created_at = $now, updated_at = $now;`,
		map[string]any{
			"key": m.Key, "name": m.Name, "description": m.Description,
			"transport": m.Transport, "command": m.Command, "args": args, "url": m.URL,
			"env": env, "headers": headers, "enabled": m.Enabled, "now": now,
		})
	if err != nil {
		return sdlc.MCPServer{}, fmt.Errorf("创建 MCP 服务失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.MCPServer{}, fmt.Errorf("创建 MCP 服务没有返回记录")
	}
	return rows[0].server(), nil
}

func (s *Store) DeleteMCPServer(ctx context.Context, key string) error {
	rows, err := list[sdlcMCPServerRow](ctx, s.db, `SELECT id FROM mcp_server WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSDLCNotFound
	}
	deleted, err := list[sdlcMCPServerRow](ctx, s.db,
		`DELETE type::record($id) RETURN BEFORE;`,
		map[string]any{"id": recordParam(recordID(rows[0].ID), "mcp_server")})
	if err != nil {
		return fmt.Errorf("删除 MCP 服务失败: %w", err)
	}
	if len(deleted) == 0 {
		return ErrSDLCNotFound
	}
	return nil
}

func (s *Store) SDLCDriverProfiles(ctx context.Context) ([]sdlc.DriverProfile, error) {
	rows, err := list[sdlcDriverProfileRow](ctx, s.db, `SELECT * FROM agent_driver_profile ORDER BY key;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.DriverProfile, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.profile())
	}
	return out, nil
}

func (s *Store) SDLCDriverProfile(ctx context.Context, key string) (sdlc.DriverProfile, error) {
	rows, err := list[sdlcDriverProfileRow](ctx, s.db, `SELECT * FROM agent_driver_profile WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return sdlc.DriverProfile{}, err
	}
	if len(rows) == 0 {
		return sdlc.DriverProfile{}, ErrSDLCNotFound
	}
	return rows[0].profile(), nil
}

func (s *Store) SDLCWorkflowTemplates(ctx context.Context) ([]sdlc.WorkflowTemplate, error) {
	rows, err := list[sdlcWorkflowTemplateRow](ctx, s.db, `SELECT * FROM workflow_template ORDER BY created_at;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.WorkflowTemplate, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.template())
	}
	return out, nil
}

// ---- work items -----------------------------------------------------------

func (s *Store) CreateWorkItem(ctx context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error) {
	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now
	if item.Status == "" {
		item.Status = sdlc.StatusOpen
	}
	rows, err := list[sdlcWorkItemRow](ctx, s.db, `
		CREATE work_item SET
			project = IF $hasProject THEN type::record($project) ELSE NONE END,
			title = $title, description = $description, type = $type, workflow_key = $workflowKey,
			workspace = IF $hasWorkspace THEN $workspace ELSE NONE END,
			status = $status, current_stage = $stage,
			intent = $intent, intent_confidence = $confidence, summary = $summary, error = $error,
			created_at = $createdAt, updated_at = $updatedAt,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END;`,
		workItemParams(item))
	if err != nil {
		return sdlc.WorkItem{}, fmt.Errorf("创建 work_item 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.WorkItem{}, fmt.Errorf("创建 work_item 没有返回记录")
	}
	return rows[0].workItem(), nil
}

func workItemParams(item sdlc.WorkItem) map[string]any {
	return map[string]any{
		"hasProject":     item.ProjectID != "",
		"project":        recordParam(item.ProjectID, "project"),
		"title":          item.Title,
		"description":    item.Description,
		"type":           string(item.Type),
		"workflowKey":    item.WorkflowKey,
		"hasWorkspace":   item.Workspace != "",
		"workspace":      item.Workspace,
		"status":         string(item.Status),
		"stage":          string(item.CurrentStage),
		"intent":         item.Intent,
		"confidence":     item.IntentConfidence,
		"summary":        item.Summary,
		"error":          item.Error,
		"createdAt":      item.CreatedAt,
		"updatedAt":      item.UpdatedAt,
		"hasCompletedAt": item.CompletedAt != nil,
		"completedAt":    timeParam(item.CompletedAt),
	}
}

func (s *Store) SDLCWorkItem(ctx context.Context, id string) (sdlc.WorkItem, error) {
	rows, err := list[sdlcWorkItemRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	if len(rows) == 0 {
		return sdlc.WorkItem{}, ErrSDLCNotFound
	}
	return rows[0].workItem(), nil
}

func (s *Store) SDLCWorkItems(ctx context.Context) ([]sdlc.WorkItem, error) {
	rows, err := list[sdlcWorkItemRow](ctx, s.db, `SELECT * FROM work_item ORDER BY created_at DESC LIMIT 200;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.WorkItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.workItem())
	}
	return out, nil
}

func (s *Store) UpdateWorkItem(ctx context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error) {
	item.UpdatedAt = time.Now().UTC()
	params := workItemParams(item)
	params["id"] = item.ID
	rows, err := list[sdlcWorkItemRow](ctx, s.db, `
		UPDATE type::record($id) SET
			title = $title, description = $description, type = $type, workflow_key = $workflowKey,
			workspace = IF $hasWorkspace THEN $workspace ELSE NONE END,
			status = $status, current_stage = $stage,
			intent = $intent, intent_confidence = $confidence, summary = $summary, error = $error,
			updated_at = $updatedAt,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END RETURN AFTER;`, params)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	if len(rows) == 0 {
		return sdlc.WorkItem{}, ErrSDLCNotFound
	}
	return rows[0].workItem(), nil
}

// ---- stage runs -----------------------------------------------------------

func (s *Store) CreateStageRun(ctx context.Context, run sdlc.StageRun) (sdlc.StageRun, error) {
	now := time.Now().UTC()
	if run.CreatedAt.IsZero() {
		run.CreatedAt = now
	}
	rows, err := list[sdlcStageRunRow](ctx, s.db, `
		CREATE stage_run SET
			work_item = type::record($workItem), stage = $stage, attempt = $attempt,
			role = $role, status = $status, outcome = $outcome, summary = $summary,
			output = IF $hasOutput THEN $output ELSE NONE END, error = $error,
			created_at = $createdAt,
			started_at = IF $hasStartedAt THEN $startedAt ELSE NONE END,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END;`,
		map[string]any{
			"workItem": run.WorkItemID, "stage": string(run.Stage), "attempt": run.Attempt,
			"role": string(run.Role), "status": string(run.Status), "outcome": string(run.Outcome),
			"summary": run.Summary, "hasOutput": run.Output != nil, "output": flexibleMap(run.Output),
			"error": run.Error, "createdAt": run.CreatedAt,
			"hasStartedAt": run.StartedAt != nil, "startedAt": timeParam(run.StartedAt),
			"hasCompletedAt": run.CompletedAt != nil, "completedAt": timeParam(run.CompletedAt),
		})
	if err != nil {
		return sdlc.StageRun{}, fmt.Errorf("创建 stage_run 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.StageRun{}, fmt.Errorf("创建 stage_run 没有返回记录")
	}
	return rows[0].stageRun(), nil
}

func (s *Store) UpdateStageRun(ctx context.Context, run sdlc.StageRun) (sdlc.StageRun, error) {
	rows, err := list[sdlcStageRunRow](ctx, s.db, `
		UPDATE type::record($id) SET
			role = $role, status = $status, outcome = $outcome, summary = $summary,
			output = IF $hasOutput THEN $output ELSE NONE END, error = $error,
			started_at = IF $hasStartedAt THEN $startedAt ELSE NONE END,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END RETURN AFTER;`,
		map[string]any{
			"id": run.ID, "role": string(run.Role), "status": string(run.Status),
			"outcome": string(run.Outcome), "summary": run.Summary,
			"hasOutput": run.Output != nil, "output": flexibleMap(run.Output),
			"error":        run.Error,
			"hasStartedAt": run.StartedAt != nil, "startedAt": timeParam(run.StartedAt),
			"hasCompletedAt": run.CompletedAt != nil, "completedAt": timeParam(run.CompletedAt),
		})
	if err != nil {
		return sdlc.StageRun{}, err
	}
	if len(rows) == 0 {
		return sdlc.StageRun{}, ErrSDLCNotFound
	}
	return rows[0].stageRun(), nil
}

func (s *Store) SDLCStageRun(ctx context.Context, id string) (sdlc.StageRun, error) {
	rows, err := list[sdlcStageRunRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.StageRun{}, err
	}
	if len(rows) == 0 {
		return sdlc.StageRun{}, ErrSDLCNotFound
	}
	return rows[0].stageRun(), nil
}

func (s *Store) SDLCStageRuns(ctx context.Context, workItemID string) ([]sdlc.StageRun, error) {
	rows, err := list[sdlcStageRunRow](ctx, s.db, `SELECT * FROM stage_run WHERE work_item = type::record($id) ORDER BY created_at, attempt;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.StageRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.stageRun())
	}
	return out, nil
}

// ---- tasks ----------------------------------------------------------------

func (s *Store) CreateTask(ctx context.Context, task sdlc.Task) (sdlc.Task, error) {
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	if task.Status == "" {
		task.Status = sdlc.TaskPending
	}
	rows, err := list[sdlcTaskRow](ctx, s.db, `
		CREATE task SET work_item = type::record($workItem), stage_run = type::record($stageRun),
			title = $title, role = $role, status = $status, summary = $summary,
			created_at = $createdAt, updated_at = $updatedAt;`,
		map[string]any{
			"workItem": task.WorkItemID, "stageRun": task.StageRunID, "title": task.Title,
			"role": string(task.Role), "status": string(task.Status), "summary": task.Summary,
			"createdAt": task.CreatedAt, "updatedAt": task.UpdatedAt,
		})
	if err != nil {
		return sdlc.Task{}, fmt.Errorf("创建 task 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Task{}, fmt.Errorf("创建 task 没有返回记录")
	}
	return rows[0].task(), nil
}

func (s *Store) UpdateTask(ctx context.Context, task sdlc.Task) (sdlc.Task, error) {
	task.UpdatedAt = time.Now().UTC()
	rows, err := list[sdlcTaskRow](ctx, s.db, `
		UPDATE type::record($id) SET status = $status, summary = $summary, updated_at = $updatedAt RETURN AFTER;`,
		map[string]any{"id": task.ID, "status": string(task.Status), "summary": task.Summary, "updatedAt": task.UpdatedAt})
	if err != nil {
		return sdlc.Task{}, err
	}
	if len(rows) == 0 {
		return sdlc.Task{}, ErrSDLCNotFound
	}
	return rows[0].task(), nil
}

func (s *Store) SDLCTask(ctx context.Context, id string) (sdlc.Task, error) {
	rows, err := list[sdlcTaskRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.Task{}, err
	}
	if len(rows) == 0 {
		return sdlc.Task{}, ErrSDLCNotFound
	}
	return rows[0].task(), nil
}

func (s *Store) SDLCTasks(ctx context.Context, workItemID string) ([]sdlc.Task, error) {
	rows, err := list[sdlcTaskRow](ctx, s.db, `SELECT * FROM task WHERE work_item = type::record($id) ORDER BY created_at;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.task())
	}
	return out, nil
}

// ---- gates ----------------------------------------------------------------

func (s *Store) CreateGate(ctx context.Context, gate sdlc.Gate) (sdlc.Gate, error) {
	if gate.CreatedAt.IsZero() {
		gate.CreatedAt = time.Now().UTC()
	}
	if gate.Kind == "" {
		gate.Kind = sdlc.GateHuman
	}
	if gate.Status == "" {
		gate.Status = sdlc.GatePending
	}
	rows, err := list[sdlcGateRow](ctx, s.db, `
		CREATE gate SET work_item = type::record($workItem), stage_run = type::record($stageRun),
			stage = $stage, kind = $kind, status = $status, title = $title, description = $description,
			decision_note = $note, decided_by = $by, created_at = $createdAt,
			decided_at = IF $hasDecidedAt THEN $decidedAt ELSE NONE END;`,
		map[string]any{
			"workItem": gate.WorkItemID, "stageRun": gate.StageRunID, "stage": string(gate.Stage),
			"kind": gate.Kind, "status": gate.Status, "title": gate.Title, "description": gate.Description,
			"note": gate.DecisionNote, "by": gate.DecidedBy, "createdAt": gate.CreatedAt,
			"hasDecidedAt": gate.DecidedAt != nil, "decidedAt": timeParam(gate.DecidedAt),
		})
	if err != nil {
		return sdlc.Gate{}, fmt.Errorf("创建 gate 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Gate{}, fmt.Errorf("创建 gate 没有返回记录")
	}
	return rows[0].gate(), nil
}

func (s *Store) UpdateGate(ctx context.Context, gate sdlc.Gate) (sdlc.Gate, error) {
	rows, err := list[sdlcGateRow](ctx, s.db, `
		UPDATE type::record($id) SET status = $status, decision_note = $note,
			decided_by = $by,
			decided_at = IF $hasDecidedAt THEN $decidedAt ELSE NONE END RETURN AFTER;`,
		map[string]any{"id": gate.ID, "status": gate.Status, "note": gate.DecisionNote,
			"by": gate.DecidedBy, "hasDecidedAt": gate.DecidedAt != nil, "decidedAt": timeParam(gate.DecidedAt)})
	if err != nil {
		return sdlc.Gate{}, err
	}
	if len(rows) == 0 {
		return sdlc.Gate{}, ErrSDLCNotFound
	}
	return rows[0].gate(), nil
}

func (s *Store) SDLCGate(ctx context.Context, id string) (sdlc.Gate, error) {
	rows, err := list[sdlcGateRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.Gate{}, err
	}
	if len(rows) == 0 {
		return sdlc.Gate{}, ErrSDLCNotFound
	}
	return rows[0].gate(), nil
}

func (s *Store) SDLCGates(ctx context.Context, workItemID string) ([]sdlc.Gate, error) {
	rows, err := list[sdlcGateRow](ctx, s.db, `SELECT * FROM gate WHERE work_item = type::record($id) ORDER BY created_at;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Gate, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.gate())
	}
	return out, nil
}

// ---- artifacts ------------------------------------------------------------

func (s *Store) CreateArtifact(ctx context.Context, art sdlc.Artifact) (sdlc.Artifact, error) {
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now().UTC()
	}
	rows, err := list[sdlcArtifactRow](ctx, s.db, `
		CREATE artifact SET work_item = type::record($workItem), stage_run = type::record($stageRun),
			kind = $kind, name = $name, content = $content,
			data = IF $hasData THEN $data ELSE NONE END, created_at = $createdAt;`,
		map[string]any{
			"workItem": art.WorkItemID, "stageRun": art.StageRunID, "kind": art.Kind,
			"name": art.Name, "content": art.Content,
			"hasData": art.Data != nil, "data": flexibleMap(art.Data), "createdAt": art.CreatedAt,
		})
	if err != nil {
		return sdlc.Artifact{}, fmt.Errorf("创建 artifact 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Artifact{}, fmt.Errorf("创建 artifact 没有返回记录")
	}
	return rows[0].artifact(), nil
}

func (s *Store) SDLCArtifacts(ctx context.Context, workItemID string) ([]sdlc.Artifact, error) {
	rows, err := list[sdlcArtifactRow](ctx, s.db, `SELECT * FROM artifact WHERE work_item = type::record($id) ORDER BY created_at;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Artifact, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.artifact())
	}
	return out, nil
}

// ---- dispatches -----------------------------------------------------------

func (s *Store) CreateDispatch(ctx context.Context, d sdlc.Dispatch) (sdlc.Dispatch, error) {
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.StartedAt.IsZero() {
		d.StartedAt = now
	}
	if d.Status == "" {
		d.Status = sdlc.DispatchRunning
	}
	rows, err := list[sdlcDispatchRow](ctx, s.db, `
		CREATE dispatch SET
			work_item = type::record($workItem), stage_run = type::record($stageRun),
			task = IF $hasTask THEN type::record($task) ELSE NONE END,
			bot = IF $hasBot THEN type::record($bot) ELSE NONE END,
			bot_key = $botKey, bot_role = $botRole, driver_key = $driverKey,
			workflow_key = $workflowKey, stage = $stage, status = $status,
			session_id = $sessionID, model = $model, permission_mode = $permissionMode, cwd = $cwd,
			prompt_version = IF $hasPromptVersion THEN type::record($promptVersion) ELSE NONE END,
			prompt_hash = $promptHash, prompt_text = $promptText, error = $error,
			usage = IF $hasUsage THEN $usage ELSE NONE END,
			created_at = $createdAt, started_at = $startedAt,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END;`,
		dispatchParams(d, true))
	if err != nil {
		return sdlc.Dispatch{}, fmt.Errorf("创建 dispatch 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.Dispatch{}, fmt.Errorf("创建 dispatch 没有返回记录")
	}
	return rows[0].dispatch(), nil
}

func dispatchParams(d sdlc.Dispatch, create bool) map[string]any {
	params := map[string]any{
		"botKey": d.BotKey, "botRole": string(d.BotRole), "driverKey": d.DriverKey,
		"workflowKey": d.WorkflowKey, "stage": string(d.Stage), "status": string(d.Status),
		"sessionID": d.SessionID, "model": d.Model, "permissionMode": d.PermissionMode,
		"cwd": d.Cwd, "promptHash": d.PromptHash, "promptText": d.PromptText,
		"error": d.Error, "usage": d.Usage, "completedAt": d.CompletedAt,
	}
	params["hasUsage"] = d.Usage != nil
	params["usage"] = flexibleMap(d.Usage)
	params["hasCompletedAt"] = d.CompletedAt != nil
	params["completedAt"] = timeParam(d.CompletedAt)
	if create {
		params["workItem"] = d.WorkItemID
		params["stageRun"] = d.StageRunID
		params["hasTask"] = d.TaskID != ""
		params["task"] = recordParam(d.TaskID, "task")
		params["hasBot"] = d.BotID != ""
		params["bot"] = recordParam(d.BotID, "bot")
		params["hasPromptVersion"] = d.PromptVersionID != ""
		params["promptVersion"] = recordParam(d.PromptVersionID, "prompt_version")
		params["createdAt"] = d.CreatedAt
		params["startedAt"] = d.StartedAt
	}
	return params
}

func (s *Store) UpdateDispatch(ctx context.Context, d sdlc.Dispatch) (sdlc.Dispatch, error) {
	rows, err := list[sdlcDispatchRow](ctx, s.db, `
		UPDATE type::record($id) SET status = $status, session_id = $sessionID,
			model = $model, permission_mode = $permissionMode, cwd = $cwd,
			error = $error, usage = IF $hasUsage THEN $usage ELSE NONE END,
			completed_at = IF $hasCompletedAt THEN $completedAt ELSE NONE END RETURN AFTER;`,
		dispatchUpdateParams(d))
	if err != nil {
		return sdlc.Dispatch{}, err
	}
	if len(rows) == 0 {
		return sdlc.Dispatch{}, ErrSDLCNotFound
	}
	return rows[0].dispatch(), nil
}

func dispatchUpdateParams(d sdlc.Dispatch) map[string]any {
	return map[string]any{
		"id": d.ID, "status": string(d.Status), "sessionID": d.SessionID,
		"model": d.Model, "permissionMode": d.PermissionMode, "cwd": d.Cwd,
		"error": d.Error, "hasUsage": d.Usage != nil, "usage": flexibleMap(d.Usage),
		"hasCompletedAt": d.CompletedAt != nil, "completedAt": timeParam(d.CompletedAt),
	}
}

func (s *Store) SDLCDispatches(ctx context.Context, workItemID string) ([]sdlc.Dispatch, error) {
	rows, err := list[sdlcDispatchRow](ctx, s.db, `SELECT * FROM dispatch WHERE work_item = type::record($id) ORDER BY created_at;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.Dispatch, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.dispatch())
	}
	return out, nil
}

func (s *Store) SDLCDispatch(ctx context.Context, id string) (sdlc.Dispatch, error) {
	rows, err := list[sdlcDispatchRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.Dispatch{}, err
	}
	if len(rows) == 0 {
		return sdlc.Dispatch{}, ErrSDLCNotFound
	}
	return rows[0].dispatch(), nil
}

func (s *Store) AppendDispatchEvent(ctx context.Context, ev sdlc.DispatchEvent) (sdlc.DispatchEvent, error) {
	for attempt := 0; attempt < 5; attempt++ {
		last, err := list[sdlcDispatchEventRow](ctx, s.db, `
			SELECT seq FROM dispatch_event WHERE dispatch = type::record($did) ORDER BY seq DESC LIMIT 1;`,
			map[string]any{"did": ev.DispatchID})
		if err != nil {
			return sdlc.DispatchEvent{}, err
		}
		seq := 1
		if len(last) > 0 {
			seq = last[0].Seq + 1
		}
		ev.Seq = seq
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = time.Now().UTC()
		}
		payload := eventMap(ev.Payload)
		rows, err := list[sdlcDispatchEventRow](ctx, s.db, `
			CREATE dispatch_event SET dispatch = type::record($did), work_item = type::record($wid),
				seq = $seq, type = $type,
				payload = IF $hasPayload THEN $payload ELSE NONE END, created_at = $createdAt;`,
			map[string]any{
				"did": ev.DispatchID, "wid": ev.WorkItemID, "seq": seq, "type": ev.Type,
				"hasPayload": payload != nil, "payload": flexibleMap(payload), "createdAt": ev.CreatedAt,
			})
		if err != nil {
			if isDispatchSeqConflict(err) {
				continue
			}
			return sdlc.DispatchEvent{}, err
		}
		if len(rows) == 0 {
			return sdlc.DispatchEvent{}, fmt.Errorf("创建 dispatch_event 没有返回记录")
		}
		return rows[0].event(), nil
	}
	return sdlc.DispatchEvent{}, ErrSeqConflict
}

func eventMap(raw json.RawMessage) map[string]any {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		return m
	}
	return map[string]any{"raw": string(raw)}
}

func isDispatchSeqConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return (strings.Contains(msg, "conflict") || strings.Contains(msg, "already contains")) &&
		strings.Contains(msg, "dispatch_event_dispatch_seq")
}

func (s *Store) SDLCDispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error) {
	rows, err := list[sdlcDispatchEventRow](ctx, s.db, `SELECT * FROM dispatch_event WHERE dispatch = type::record($id) ORDER BY seq;`, map[string]any{"id": dispatchID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.DispatchEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}

// ---- inbox ----------------------------------------------------------------

func (s *Store) CreateInboxMessage(ctx context.Context, msg sdlc.InboxMessage) (sdlc.InboxMessage, error) {
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	rows, err := list[sdlcInboxMessageRow](ctx, s.db, `
		CREATE inbox_message SET work_item = type::record($workItem), sender = $sender,
			recipient = $recipient, kind = $kind, content = $content,
			data = IF $hasData THEN $data ELSE NONE END, created_at = $createdAt;`,
		map[string]any{
			"workItem": msg.WorkItemID, "sender": msg.From, "recipient": msg.To,
			"kind": msg.Kind, "content": msg.Content,
			"hasData": msg.Data != nil, "data": flexibleMap(msg.Data), "createdAt": msg.CreatedAt,
		})
	if err != nil {
		return sdlc.InboxMessage{}, fmt.Errorf("创建 inbox_message 失败: %w", err)
	}
	if len(rows) == 0 {
		return sdlc.InboxMessage{}, fmt.Errorf("创建 inbox_message 没有返回记录")
	}
	return rows[0].message(), nil
}

func (s *Store) SDLCInboxMessages(ctx context.Context, workItemID string) ([]sdlc.InboxMessage, error) {
	rows, err := list[sdlcInboxMessageRow](ctx, s.db, `SELECT * FROM inbox_message WHERE work_item = type::record($id) ORDER BY created_at;`, map[string]any{"id": workItemID})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.InboxMessage, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.message())
	}
	return out, nil
}

// ---- prompt versions ------------------------------------------------------

// SavePromptVersion stores an immutable prompt snapshot. Re-saving the same
// hash returns the existing version; a new hash gets the next version number.
func (s *Store) SavePromptVersion(ctx context.Context, templateKey, name, description string, ver sdlc.PromptVersion) (sdlc.PromptVersion, error) {
	now := time.Now().UTC()
	rows, err := list[sdlcPromptTemplateRow](ctx, s.db, `SELECT * FROM prompt_template WHERE key = $key LIMIT 1;`, map[string]any{"key": templateKey})
	if err != nil {
		return sdlc.PromptVersion{}, err
	}
	var tmplID string
	if len(rows) == 0 {
		created, err := list[sdlcPromptTemplateRow](ctx, s.db, `
			CREATE prompt_template SET key = $key, name = $name, description = $description,
				created_at = $now, updated_at = $now;`,
			map[string]any{"key": templateKey, "name": name, "description": description, "now": now})
		if err != nil {
			// Another writer may have created it concurrently.
			rows, rerr := list[sdlcPromptTemplateRow](ctx, s.db, `SELECT * FROM prompt_template WHERE key = $key LIMIT 1;`, map[string]any{"key": templateKey})
			if rerr != nil || len(rows) == 0 {
				return sdlc.PromptVersion{}, fmt.Errorf("创建 prompt_template 失败: %w", err)
			}
			tmplID = rows[0].id()
		} else if len(created) > 0 {
			tmplID = created[0].id()
		}
	} else {
		tmplID = rows[0].id()
	}
	if tmplID == "" {
		return sdlc.PromptVersion{}, fmt.Errorf("prompt_template %s 没有 id", templateKey)
	}

	existing, err := s.promptVersionByHash(ctx, tmplID, ver.Hash)
	if err != nil {
		return sdlc.PromptVersion{}, err
	}
	if existing != nil {
		return *existing, nil
	}

	for attempt := 0; attempt < 5; attempt++ {
		last, err := list[sdlcPromptVersionRow](ctx, s.db, `
			SELECT version FROM prompt_version WHERE template = type::record($tid) ORDER BY version DESC LIMIT 1;`,
			map[string]any{"tid": tmplID})
		if err != nil {
			return sdlc.PromptVersion{}, err
		}
		next := 1
		if len(last) > 0 {
			next = last[0].Version + 1
		}
		rows, err := list[sdlcPromptVersionRow](ctx, s.db, `
			CREATE prompt_version SET template = type::record($tid), template_key = $key,
				version = $next, hash = $hash, text = $text,
				layers = IF $hasLayers THEN $layers ELSE NONE END, created_at = $now;`,
			map[string]any{
				"tid": tmplID, "key": templateKey, "next": next, "hash": ver.Hash,
				"text": ver.Text, "hasLayers": ver.Layers != nil, "layers": flexibleMap(ver.Layers), "now": now,
			})
		if err != nil {
			if existing, _ := s.promptVersionByHash(ctx, tmplID, ver.Hash); existing != nil {
				return *existing, nil
			}
			if strings.Contains(err.Error(), "prompt_version_version") || strings.Contains(err.Error(), "already contains") {
				continue
			}
			return sdlc.PromptVersion{}, fmt.Errorf("创建 prompt_version 失败: %w", err)
		}
		if len(rows) == 0 {
			return sdlc.PromptVersion{}, fmt.Errorf("创建 prompt_version 没有返回记录")
		}
		return rows[0].version(), nil
	}
	return sdlc.PromptVersion{}, ErrSeqConflict
}

func (s *Store) promptVersionByHash(ctx context.Context, templateID, hash string) (*sdlc.PromptVersion, error) {
	rows, err := list[sdlcPromptVersionRow](ctx, s.db, `
		SELECT * FROM prompt_version WHERE template = type::record($tid) AND hash = $hash LIMIT 1;`,
		map[string]any{"tid": templateID, "hash": hash})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	v := rows[0].version()
	return &v, nil
}

func (s *Store) SDLCPromptVersion(ctx context.Context, id string) (sdlc.PromptVersion, error) {
	rows, err := list[sdlcPromptVersionRow](ctx, s.db, `SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return sdlc.PromptVersion{}, err
	}
	if len(rows) == 0 {
		return sdlc.PromptVersion{}, ErrSDLCNotFound
	}
	return rows[0].version(), nil
}

func (s *Store) SDLCPromptVersions(ctx context.Context, templateKey string) ([]sdlc.PromptVersion, error) {
	rows, err := list[sdlcPromptVersionRow](ctx, s.db, `
		SELECT * FROM prompt_version WHERE template_key = $key ORDER BY version DESC;`,
		map[string]any{"key": templateKey})
	if err != nil {
		return nil, err
	}
	out := make([]sdlc.PromptVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.version())
	}
	return out, nil
}

// ---- restart recovery -----------------------------------------------------

// RecoverInterruptedSDLC marks state left running by a previous process as
// interrupted/blocked so work items can be retried after restart.
func (s *Store) RecoverInterruptedSDLC(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	dispatches, err := list[sdlcDispatchRow](ctx, s.db, `SELECT * FROM dispatch WHERE status = 'running';`, nil)
	if err != nil {
		return 0, err
	}
	for _, d := range dispatches {
		row := d.dispatch()
		row.Status = sdlc.DispatchInterrupted
		row.Error = "服务重启，派发中断"
		row.CompletedAt = &now
		if _, err := s.UpdateDispatch(ctx, row); err != nil {
			return 0, err
		}
		payload, _ := json.Marshal(map[string]any{"message": row.Error})
		_, _ = s.AppendDispatchEvent(ctx, sdlc.DispatchEvent{
			DispatchID: row.ID, WorkItemID: row.WorkItemID, Type: "error", Payload: payload, CreatedAt: now,
		})
	}

	runs, err := list[sdlcStageRunRow](ctx, s.db, `SELECT * FROM stage_run WHERE status = 'running';`, nil)
	if err != nil {
		return 0, err
	}
	for _, r := range runs {
		row := r.stageRun()
		row.Status = sdlc.StageInterrupted
		if row.Error == "" {
			row.Error = "服务重启，阶段中断"
		}
		row.CompletedAt = &now
		if _, err := s.UpdateStageRun(ctx, row); err != nil {
			return 0, err
		}
	}

	tasks, err := list[sdlcTaskRow](ctx, s.db, `SELECT * FROM task WHERE status = 'in_progress';`, nil)
	if err != nil {
		return 0, err
	}
	for _, t := range tasks {
		row := t.task()
		row.Status = sdlc.TaskFailed
		if row.Summary == "" {
			row.Summary = "服务重启，任务中断"
		}
		if _, err := s.UpdateTask(ctx, row); err != nil {
			return 0, err
		}
	}

	items, err := list[sdlcWorkItemRow](ctx, s.db, `SELECT * FROM work_item WHERE status = 'in_progress';`, nil)
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		row := it.workItem()
		row.Status = sdlc.StatusBlocked
		row.Error = "服务重启，任务中断，可重试"
		if _, err := s.UpdateWorkItem(ctx, row); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

// ---- row types ------------------------------------------------------------

type sdlcBotRow struct {
	ID               *models.RecordID `json:"id,omitempty"`
	Key              string           `json:"key"`
	Name             string           `json:"name"`
	Role             string           `json:"role"`
	Description      string           `json:"description"`
	SystemPrompt     string           `json:"system_prompt"`
	DriverProfileKey string           `json:"driver_profile_key"`
	AllowedTools     []string         `json:"allowed_tools"`
	SkillKeys        []string         `json:"skill_keys"`
	Enabled          bool             `json:"enabled"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

func (r sdlcBotRow) bot() sdlc.Bot {
	tools := r.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	skillKeys := r.SkillKeys
	if skillKeys == nil {
		skillKeys = []string{}
	}
	return sdlc.Bot{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Role: sdlc.BotRole(r.Role),
		Description: r.Description, SystemPrompt: r.SystemPrompt,
		DriverProfileKey: r.DriverProfileKey, AllowedTools: tools, SkillKeys: skillKeys,
		Enabled: r.Enabled, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcSkillRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Path        string           `json:"path"`
	Source      string           `json:"source"`
	SourcePath  string           `json:"source_path"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

func (r sdlcSkillRow) skill() sdlc.Skill {
	return sdlc.Skill{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Description: r.Description,
		Path: r.Path, Source: r.Source, SourcePath: r.SourcePath,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcMCPServerRow struct {
	ID          *models.RecordID  `json:"id,omitempty"`
	Key         string            `json:"key"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	URL         string            `json:"url"`
	Env         map[string]string `json:"env"`
	Headers     map[string]string `json:"headers"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func (r sdlcMCPServerRow) server() sdlc.MCPServer {
	args := r.Args
	if args == nil {
		args = []string{}
	}
	env := r.Env
	if env == nil {
		env = map[string]string{}
	}
	headers := r.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	return sdlc.MCPServer{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Description: r.Description,
		Transport: r.Transport, Command: r.Command, Args: args, URL: r.URL,
		Env: env, Headers: headers, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcDriverProfileRow struct {
	ID             *models.RecordID `json:"id,omitempty"`
	Key            string           `json:"key"`
	Name           string           `json:"name"`
	Driver         string           `json:"driver"`
	Model          string           `json:"model"`
	PermissionMode string           `json:"permission_mode"`
	TimeoutSeconds int              `json:"timeout_seconds"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

func (r sdlcDriverProfileRow) profile() sdlc.DriverProfile {
	return sdlc.DriverProfile{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Driver: r.Driver,
		Model: r.Model, PermissionMode: r.PermissionMode, TimeoutSeconds: r.TimeoutSeconds,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcWorkflowTemplateRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Type        string           `json:"type"`
	Version     int              `json:"version"`
	Workflow    sdlc.Workflow    `json:"workflow"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

func (r sdlcWorkflowTemplateRow) template() sdlc.WorkflowTemplate {
	return sdlc.WorkflowTemplate{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Description: r.Description,
		Type: sdlc.WorkItemType(r.Type), Version: r.Version, Workflow: r.Workflow,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcWorkItemRow struct {
	ID               *models.RecordID `json:"id,omitempty"`
	Project          *models.RecordID `json:"project"`
	Title            string           `json:"title"`
	Description      string           `json:"description"`
	Type             string           `json:"type"`
	WorkflowKey      string           `json:"workflow_key"`
	Workspace        string           `json:"workspace"`
	Status           string           `json:"status"`
	CurrentStage     string           `json:"current_stage"`
	Intent           string           `json:"intent"`
	IntentConfidence float64          `json:"intent_confidence"`
	Summary          string           `json:"summary"`
	Error            string           `json:"error"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
	CompletedAt      *time.Time       `json:"completed_at"`
}

func (r sdlcWorkItemRow) workItem() sdlc.WorkItem {
	return sdlc.WorkItem{
		ID: recordID(r.ID), ProjectID: ptrRecordID(r.Project), Title: r.Title,
		Description: r.Description, Type: sdlc.WorkItemType(r.Type), WorkflowKey: r.WorkflowKey,
		Workspace: r.Workspace, Status: sdlc.WorkItemStatus(r.Status),
		CurrentStage: sdlc.StageName(r.CurrentStage), Intent: r.Intent,
		IntentConfidence: r.IntentConfidence, Summary: r.Summary, Error: r.Error,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, CompletedAt: r.CompletedAt,
	}
}

type sdlcStageRunRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	WorkItem    *models.RecordID `json:"work_item"`
	Stage       string           `json:"stage"`
	Attempt     int              `json:"attempt"`
	Role        string           `json:"role"`
	Status      string           `json:"status"`
	Outcome     string           `json:"outcome"`
	Summary     string           `json:"summary"`
	Output      map[string]any   `json:"output"`
	Error       string           `json:"error"`
	CreatedAt   time.Time        `json:"created_at"`
	StartedAt   *time.Time       `json:"started_at"`
	CompletedAt *time.Time       `json:"completed_at"`
}

func (r sdlcStageRunRow) stageRun() sdlc.StageRun {
	return sdlc.StageRun{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), Stage: sdlc.StageName(r.Stage),
		Attempt: r.Attempt, Role: sdlc.BotRole(r.Role), Status: sdlc.StageRunStatus(r.Status),
		Outcome: r.Outcome, Summary: r.Summary, Output: r.Output,
		Error: r.Error, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
	}
}

type sdlcTaskRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	WorkItem  *models.RecordID `json:"work_item"`
	StageRun  *models.RecordID `json:"stage_run"`
	Title     string           `json:"title"`
	Role      string           `json:"role"`
	Status    string           `json:"status"`
	Summary   string           `json:"summary"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

func (r sdlcTaskRow) task() sdlc.Task {
	return sdlc.Task{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), StageRunID: ptrRecordID(r.StageRun),
		Title: r.Title, Role: sdlc.BotRole(r.Role), Status: sdlc.TaskStatus(r.Status),
		Summary: r.Summary, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

type sdlcGateRow struct {
	ID           *models.RecordID `json:"id,omitempty"`
	WorkItem     *models.RecordID `json:"work_item"`
	StageRun     *models.RecordID `json:"stage_run"`
	Stage        string           `json:"stage"`
	Kind         string           `json:"kind"`
	Status       string           `json:"status"`
	Title        string           `json:"title"`
	Description  string           `json:"description"`
	DecisionNote string           `json:"decision_note"`
	DecidedBy    string           `json:"decided_by"`
	CreatedAt    time.Time        `json:"created_at"`
	DecidedAt    *time.Time       `json:"decided_at"`
}

func (r sdlcGateRow) gate() sdlc.Gate {
	return sdlc.Gate{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), StageRunID: ptrRecordID(r.StageRun),
		Stage: sdlc.StageName(r.Stage), Kind: sdlc.GateKind(r.Kind), Status: sdlc.GateStatus(r.Status),
		Title: r.Title, Description: r.Description, DecisionNote: r.DecisionNote,
		DecidedBy: r.DecidedBy, CreatedAt: r.CreatedAt, DecidedAt: r.DecidedAt,
	}
}

type sdlcArtifactRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	WorkItem  *models.RecordID `json:"work_item"`
	StageRun  *models.RecordID `json:"stage_run"`
	Kind      string           `json:"kind"`
	Name      string           `json:"name"`
	Content   string           `json:"content"`
	Data      map[string]any   `json:"data"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r sdlcArtifactRow) artifact() sdlc.Artifact {
	return sdlc.Artifact{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), StageRunID: ptrRecordID(r.StageRun),
		Kind: r.Kind, Name: r.Name, Content: r.Content, Data: r.Data, CreatedAt: r.CreatedAt,
	}
}

type sdlcDispatchRow struct {
	ID             *models.RecordID `json:"id,omitempty"`
	WorkItem       *models.RecordID `json:"work_item"`
	StageRun       *models.RecordID `json:"stage_run"`
	Task           *models.RecordID `json:"task"`
	Bot            *models.RecordID `json:"bot"`
	BotKey         string           `json:"bot_key"`
	BotRole        string           `json:"bot_role"`
	DriverKey      string           `json:"driver_key"`
	WorkflowKey    string           `json:"workflow_key"`
	Stage          string           `json:"stage"`
	Status         string           `json:"status"`
	SessionID      string           `json:"session_id"`
	Model          string           `json:"model"`
	PermissionMode string           `json:"permission_mode"`
	Cwd            string           `json:"cwd"`
	PromptVersion  *models.RecordID `json:"prompt_version"`
	PromptHash     string           `json:"prompt_hash"`
	PromptText     string           `json:"prompt_text"`
	Error          string           `json:"error"`
	Usage          map[string]any   `json:"usage"`
	CreatedAt      time.Time        `json:"created_at"`
	StartedAt      time.Time        `json:"started_at"`
	CompletedAt    *time.Time       `json:"completed_at"`
}

func (r sdlcDispatchRow) dispatch() sdlc.Dispatch {
	return sdlc.Dispatch{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), StageRunID: ptrRecordID(r.StageRun),
		TaskID: ptrRecordID(r.Task), BotID: ptrRecordID(r.Bot), BotKey: r.BotKey,
		BotRole: sdlc.BotRole(r.BotRole), DriverKey: r.DriverKey, WorkflowKey: r.WorkflowKey,
		Stage: sdlc.StageName(r.Stage), Status: sdlc.DispatchStatus(r.Status),
		SessionID: r.SessionID, Model: r.Model, PermissionMode: r.PermissionMode, Cwd: r.Cwd,
		PromptVersionID: ptrRecordID(r.PromptVersion), PromptHash: r.PromptHash,
		PromptText: r.PromptText, Error: r.Error, Usage: r.Usage,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
	}
}

type sdlcDispatchEventRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Dispatch  *models.RecordID `json:"dispatch"`
	WorkItem  *models.RecordID `json:"work_item"`
	Seq       int              `json:"seq"`
	Type      string           `json:"type"`
	Payload   map[string]any   `json:"payload"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r sdlcDispatchEventRow) event() sdlc.DispatchEvent {
	payload, _ := json.Marshal(r.Payload)
	return sdlc.DispatchEvent{
		ID: recordID(r.ID), DispatchID: ptrRecordID(r.Dispatch), WorkItemID: ptrRecordID(r.WorkItem),
		Seq: r.Seq, Type: r.Type, Payload: payload, CreatedAt: r.CreatedAt,
	}
}

type sdlcInboxMessageRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	WorkItem  *models.RecordID `json:"work_item"`
	Sender    string           `json:"sender"`
	Recipient string           `json:"recipient"`
	Kind      string           `json:"kind"`
	Content   string           `json:"content"`
	Data      map[string]any   `json:"data"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r sdlcInboxMessageRow) message() sdlc.InboxMessage {
	return sdlc.InboxMessage{
		ID: recordID(r.ID), WorkItemID: ptrRecordID(r.WorkItem), From: r.Sender, To: r.Recipient,
		Kind: r.Kind, Content: r.Content, Data: r.Data, CreatedAt: r.CreatedAt,
	}
}

type sdlcPromptTemplateRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

func (r sdlcPromptTemplateRow) id() string { return recordID(r.ID) }

type sdlcPromptVersionRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Template    *models.RecordID `json:"template"`
	TemplateKey string           `json:"template_key"`
	Version     int              `json:"version"`
	Hash        string           `json:"hash"`
	Text        string           `json:"text"`
	Layers      map[string]any   `json:"layers"`
	CreatedAt   time.Time        `json:"created_at"`
}

func (r sdlcPromptVersionRow) version() sdlc.PromptVersion {
	return sdlc.PromptVersion{
		ID: recordID(r.ID), TemplateID: ptrRecordID(r.Template), TemplateKey: r.TemplateKey,
		Version: r.Version, Hash: r.Hash, Text: r.Text, Layers: r.Layers, CreatedAt: r.CreatedAt,
	}
}
