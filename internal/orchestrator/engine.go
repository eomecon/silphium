package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/bot"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/prompt"
	"github.com/eomecon/silphium/internal/sdlc"
)

var (
	ErrNotFound      = errors.New("SDLC 记录不存在")
	ErrAlreadyExists = errors.New("SDLC 记录已存在")
	ErrInvalidInput  = errors.New("SDLC 输入无效")
	ErrInvalidState  = errors.New("工作项当前状态不允许该操作")
	ErrActiveRun     = errors.New("工作项已有运行中的任务")
	ErrClosed        = errors.New("编排引擎已停止")
	ErrUserCancel    = errors.New("用户取消")
	ErrShutdown      = errors.New("服务停止")
)

// BotInput is the user-facing bot creation/update payload.
type BotInput struct {
	Key              string
	Name             string
	Role             sdlc.BotRole
	Description      string
	SystemPrompt     string
	DriverProfileKey string
	AllowedTools     []string
	SkillKeys        []string
	Enabled          *bool
}

// MCPInput is the user-facing MCP server create/update payload.
type MCPInput struct {
	Key         string
	Name        string
	Description string
	Transport   string
	Command     string
	Args        []string
	URL         string
	Env         map[string]string
	Headers     map[string]string
	Enabled     *bool
}

// CreateInput is the user-facing work item creation payload.
type CreateInput struct {
	Title       string
	Description string
	Workspace   string
	Type        sdlc.WorkItemType
	WorkflowKey string
}

type activeEntry struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// Engine owns the SDLC state machine and drives Agent CLIs.
type Engine struct {
	store    Store
	registry *driver.Registry
	hub      *Hub

	opMu sync.Mutex

	activeMu sync.Mutex
	active   map[string]*activeEntry
	closed   bool
}

func New(store Store, registry *driver.Registry) *Engine {
	if registry == nil {
		registry = driver.NewRegistry()
	}
	return &Engine{
		store:    store,
		registry: registry,
		hub:      NewHub(),
		active:   map[string]*activeEntry{},
	}
}

// Hub exposes the event stream for SSE endpoints.
func (e *Engine) Hub() *Hub { return e.hub }

// Init seeds built-in bots/workflows/driver profiles and recovers state left
// running by a previous process.
func (e *Engine) Init(ctx context.Context) (int, error) {
	if err := e.store.EnsureSDLCSeeds(ctx, bot.BuiltinBots(), bot.BuiltinDriverProfile(), sdlc.BuiltinWorkflows()); err != nil {
		return 0, err
	}
	return e.store.RecoverInterruptedSDLC(ctx)
}

// WorkItemDetail is the aggregate returned for one work item.
type WorkItemDetail struct {
	WorkItem       sdlc.WorkItem        `json:"work_item"`
	StageRuns      []sdlc.StageRun      `json:"stage_runs"`
	Tasks          []sdlc.Task          `json:"tasks"`
	Gates          []sdlc.Gate          `json:"gates"`
	Dispatches     []sdlc.Dispatch      `json:"dispatches"`
	Artifacts      []sdlc.Artifact      `json:"artifacts"`
	Inbox          []sdlc.InboxMessage  `json:"inbox"`
	PromptVersions []sdlc.PromptVersion `json:"prompt_versions"`
}

// CreateWorkItem classifies the request when needed and persists an open item.
func (e *Engine) CreateWorkItem(ctx context.Context, in CreateInput) (sdlc.WorkItem, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return sdlc.WorkItem{}, fmt.Errorf("%w: 标题不能为空", ErrInvalidInput)
	}
	workspace, err := validateWorkspace(in.Workspace)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	intent := bot.ClassifyIntent(title + "\n" + in.Description)
	workflowKey := strings.TrimSpace(in.WorkflowKey)
	if workflowKey == "" {
		if in.Type != "" {
			if wf, ok := sdlc.WorkflowForType(in.Type); ok {
				workflowKey = wf.Key
			} else {
				workflowKey = string(in.Type)
			}
		} else {
			workflowKey = intent.Workflow
		}
	}
	wf, err := e.resolveWorkflowByKey(ctx, workflowKey)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	confidence := intent.Confidence
	if in.Type != "" || strings.TrimSpace(in.WorkflowKey) != "" {
		confidence = 1.0
	}
	item := sdlc.WorkItem{
		Title:            title,
		Description:      in.Description,
		Type:             wf.Type,
		WorkflowKey:      wf.Key,
		Workspace:        workspace,
		Status:           sdlc.StatusOpen,
		CurrentStage:     wf.Start,
		Intent:           wf.Key,
		IntentConfidence: confidence,
	}
	item, err = e.store.CreateWorkItem(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	e.publish("work_item", item.ID, item)
	return item, nil
}

func validateWorkspace(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: 请选择工作区目录", ErrInvalidInput)
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~"))
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("%w: 工作区路径无效: %v", ErrInvalidInput, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("%w: 工作区不可用: %v", ErrInvalidInput, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: 工作区不是目录: %s", ErrInvalidInput, abs)
	}
	return abs, nil
}

func (e *Engine) ListWorkItems(ctx context.Context) ([]sdlc.WorkItem, error) {
	return e.store.SDLCWorkItems(ctx)
}

// GetDetail loads everything needed to render one work item.
func (e *Engine) GetDetail(ctx context.Context, id string) (WorkItemDetail, error) {
	item, err := e.store.SDLCWorkItem(ctx, id)
	if err != nil {
		return WorkItemDetail{}, mapNotFound(err)
	}
	detail := WorkItemDetail{WorkItem: item}
	if detail.StageRuns, err = e.store.SDLCStageRuns(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	if detail.Tasks, err = e.store.SDLCTasks(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	if detail.Gates, err = e.store.SDLCGates(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	if detail.Dispatches, err = e.store.SDLCDispatches(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	if detail.Artifacts, err = e.store.SDLCArtifacts(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	if detail.Inbox, err = e.store.SDLCInboxMessages(ctx, id); err != nil {
		return WorkItemDetail{}, err
	}
	seen := map[string]bool{}
	for _, d := range detail.Dispatches {
		if d.PromptVersionID == "" || seen[d.PromptVersionID] {
			continue
		}
		seen[d.PromptVersionID] = true
		pv, perr := e.store.SDLCPromptVersion(ctx, d.PromptVersionID)
		if perr == nil {
			detail.PromptVersions = append(detail.PromptVersions, pv)
		}
	}
	if detail.PromptVersions == nil {
		detail.PromptVersions = []sdlc.PromptVersion{}
	}
	return detail, nil
}

func mapNotFound(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "不存在") || errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func (e *Engine) WorkflowTemplates(ctx context.Context) ([]sdlc.WorkflowTemplate, error) {
	rows, err := e.store.SDLCWorkflowTemplates(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		return rows, nil
	}
	builtins := sdlc.BuiltinWorkflows()
	out := make([]sdlc.WorkflowTemplate, 0, len(builtins))
	for _, wf := range builtins {
		out = append(out, sdlc.WorkflowTemplate{
			Key: wf.Key, Name: wf.Name, Description: wf.Description,
			Type: wf.Type, Version: wf.Version, Workflow: wf,
		})
	}
	return out, nil
}

func (e *Engine) Bots(ctx context.Context) ([]sdlc.Bot, error) {
	rows, err := e.store.SDLCBots(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		return rows, nil
	}
	return bot.BuiltinBots(), nil
}

func (e *Engine) Skills(ctx context.Context) ([]sdlc.Skill, error) {
	rows, err := e.store.SDLCSkills(ctx)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []sdlc.Skill{}
	}
	return rows, nil
}

func (e *Engine) MCPServers(ctx context.Context) ([]sdlc.MCPServer, error) {
	rows, err := e.store.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []sdlc.MCPServer{}
	}
	return rows, nil
}

func (e *Engine) CreateMCPServer(ctx context.Context, in MCPInput) (sdlc.MCPServer, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.MCPServer{}, ErrClosed
	}
	server, err := buildMCPServer(in, nil)
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	if _, err := e.store.MCPServer(ctx, server.Key); err == nil {
		return sdlc.MCPServer{}, fmt.Errorf("%w: MCP 服务 %q 已存在", ErrAlreadyExists, server.Key)
	} else if !errors.Is(err, ErrNotFound) && !strings.Contains(err.Error(), "不存在") {
		return sdlc.MCPServer{}, err
	}
	created, err := e.store.UpsertMCPServer(ctx, server)
	if err != nil {
		return sdlc.MCPServer{}, mapBotStoreError(err)
	}
	return created, nil
}

func (e *Engine) UpdateMCPServer(ctx context.Context, key string, in MCPInput) (sdlc.MCPServer, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.MCPServer{}, ErrClosed
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return sdlc.MCPServer{}, fmt.Errorf("%w: MCP 服务 key 不能为空", ErrInvalidInput)
	}
	existing, err := e.store.MCPServer(ctx, key)
	if err != nil {
		return sdlc.MCPServer{}, mapBotStoreError(err)
	}
	in.Key = key
	server, err := buildMCPServer(in, &existing)
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	updated, err := e.store.UpsertMCPServer(ctx, server)
	if err != nil {
		return sdlc.MCPServer{}, mapBotStoreError(err)
	}
	return updated, nil
}

func (e *Engine) DeleteMCPServer(ctx context.Context, key string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return ErrClosed
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("%w: MCP 服务 key 不能为空", ErrInvalidInput)
	}
	return mapBotStoreError(e.store.DeleteMCPServer(ctx, key))
}

func buildMCPServer(in MCPInput, existing *sdlc.MCPServer) (sdlc.MCPServer, error) {
	key := strings.TrimSpace(in.Key)
	if !validBotKey(key) {
		return sdlc.MCPServer{}, fmt.Errorf("%w: MCP 服务 key 只能使用小写字母、数字、- 和 _，且不能以符号开头", ErrInvalidInput)
	}
	transport := strings.ToLower(strings.TrimSpace(in.Transport))
	if transport == "" {
		transport = "stdio"
	}
	switch transport {
	case "stdio":
		if strings.TrimSpace(in.Command) == "" {
			return sdlc.MCPServer{}, fmt.Errorf("%w: stdio MCP 服务需要填写启动命令", ErrInvalidInput)
		}
	case "sse", "http", "ws":
		url := strings.TrimSpace(in.URL)
		if transport == "sse" || transport == "http" {
			if !strings.HasPrefix(strings.ToLower(url), "http://") && !strings.HasPrefix(strings.ToLower(url), "https://") {
				return sdlc.MCPServer{}, fmt.Errorf("%w: %s MCP 服务需要填写 http(s) URL", ErrInvalidInput, transport)
			}
		} else if !strings.HasPrefix(strings.ToLower(url), "ws://") && !strings.HasPrefix(strings.ToLower(url), "wss://") {
			return sdlc.MCPServer{}, fmt.Errorf("%w: ws MCP 服务需要填写 ws(s) URL", ErrInvalidInput)
		}
	default:
		return sdlc.MCPServer{}, fmt.Errorf("%w: 不支持的 MCP 传输方式 %q", ErrInvalidInput, transport)
	}
	env, err := normalizeKV(in.Env, "环境变量")
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	headers, err := normalizeKV(in.Headers, "请求头")
	if err != nil {
		return sdlc.MCPServer{}, err
	}
	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = key
	}
	return sdlc.MCPServer{
		Key: key, Name: name, Description: strings.TrimSpace(in.Description),
		Transport: transport, Command: strings.TrimSpace(in.Command),
		Args: normalizeTools(in.Args), URL: strings.TrimSpace(in.URL),
		Env: env, Headers: headers, Enabled: enabled,
	}, nil
}

func normalizeKV(values map[string]string, label string) (map[string]string, error) {
	out := make(map[string]string, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, fmt.Errorf("%w: %s名称不能为空", ErrInvalidInput, label)
		}
		out[key] = strings.TrimSpace(value)
	}
	return out, nil
}

func (e *Engine) resolveMCP(ctx context.Context) ([]driver.MCP, error) {
	rows, err := e.store.MCPServers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]driver.MCP, 0, len(rows))
	for _, row := range rows {
		if !row.Enabled {
			continue
		}
		out = append(out, driver.MCP{
			Key: row.Key, Transport: row.Transport, Command: row.Command,
			Args: append([]string(nil), row.Args...), URL: row.URL,
			Env: copyStringMap(row.Env), Headers: copyStringMap(row.Headers),
		})
	}
	return out, nil
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func (e *Engine) CreateBot(ctx context.Context, in BotInput) (sdlc.Bot, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.Bot{}, ErrClosed
	}
	b, err := e.buildBot(ctx, strings.TrimSpace(in.Key), in, nil)
	if err != nil {
		return sdlc.Bot{}, err
	}
	created, err := e.store.CreateBot(ctx, b)
	if err != nil {
		return sdlc.Bot{}, mapBotStoreError(err)
	}
	if created.AllowedTools == nil {
		created.AllowedTools = []string{}
	}
	return created, nil
}

func (e *Engine) UpdateBot(ctx context.Context, key string, in BotInput) (sdlc.Bot, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.Bot{}, ErrClosed
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return sdlc.Bot{}, fmt.Errorf("%w: Bot key 不能为空", ErrInvalidInput)
	}
	existing, err := e.store.SDLCBot(ctx, key)
	if err != nil {
		return sdlc.Bot{}, mapBotStoreError(err)
	}
	b, err := e.buildBot(ctx, key, in, &existing)
	if err != nil {
		return sdlc.Bot{}, err
	}
	updated, err := e.store.UpdateBot(ctx, b)
	if err != nil {
		return sdlc.Bot{}, mapBotStoreError(err)
	}
	if updated.AllowedTools == nil {
		updated.AllowedTools = []string{}
	}
	return updated, nil
}

func (e *Engine) DeleteBot(ctx context.Context, key string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return ErrClosed
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("%w: Bot key 不能为空", ErrInvalidInput)
	}
	if bot.IsBuiltinKey(key) {
		return fmt.Errorf("%w: 内置 Bot 不可删除，可改为停用", ErrInvalidInput)
	}
	if err := e.store.DeleteBot(ctx, key); err != nil {
		return mapBotStoreError(err)
	}
	return nil
}

func (e *Engine) buildBot(ctx context.Context, key string, in BotInput, existing *sdlc.Bot) (sdlc.Bot, error) {
	if !validBotKey(key) {
		return sdlc.Bot{}, fmt.Errorf("%w: key 只能包含小写字母、数字、- 和 _，且以字母或数字开头（最长 64 位）", ErrInvalidInput)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return sdlc.Bot{}, fmt.Errorf("%w: 名称不能为空", ErrInvalidInput)
	}
	role := sdlc.BotRole(strings.TrimSpace(string(in.Role)))
	if role == "" && existing != nil {
		role = existing.Role
	}
	if !sdlc.ValidBotRole(role) {
		return sdlc.Bot{}, fmt.Errorf("%w: 未知角色 %q", ErrInvalidInput, role)
	}
	profileKey := strings.TrimSpace(in.DriverProfileKey)
	if profileKey == "" {
		if existing != nil {
			profileKey = existing.DriverProfileKey
		} else {
			profileKey = "qodercn"
		}
	}
	if _, err := e.resolveDriverProfile(ctx, profileKey); err != nil {
		return sdlc.Bot{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	tools := normalizeTools(in.AllowedTools)
	if in.AllowedTools == nil && existing != nil {
		tools = append([]string{}, existing.AllowedTools...)
	}
	skillKeys := normalizeSkillKeys(in.SkillKeys)
	if in.SkillKeys == nil && existing != nil {
		skillKeys = append([]string{}, existing.SkillKeys...)
	}
	for _, skillKey := range skillKeys {
		if _, err := e.store.SDLCSkill(ctx, skillKey); err != nil {
			return sdlc.Bot{}, fmt.Errorf("%w: 技能 %q 不存在", ErrInvalidInput, skillKey)
		}
	}
	b := sdlc.Bot{
		Key:              key,
		Name:             name,
		Role:             role,
		Description:      strings.TrimSpace(in.Description),
		SystemPrompt:     strings.TrimSpace(in.SystemPrompt),
		DriverProfileKey: profileKey,
		AllowedTools:     tools,
		SkillKeys:        skillKeys,
		Enabled:          enabled,
	}
	if existing != nil {
		b.ID = existing.ID
		b.CreatedAt = existing.CreatedAt
		b.UpdatedAt = existing.UpdatedAt
	}
	return b, nil
}

func validBotKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			if i == 0 && (c == '-' || c == '_') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func normalizeTools(tools []string) []string {
	if len(tools) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(tools))
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		tool = strings.TrimSpace(tool)
		if tool == "" || seen[tool] {
			continue
		}
		seen[tool] = true
		out = append(out, tool)
	}
	return out
}

func normalizeSkillKeys(keys []string) []string {
	return normalizeTools(keys)
}

func mapBotStoreError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrAlreadyExists) || strings.Contains(err.Error(), "已存在") {
		return ErrAlreadyExists
	}
	if errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "不存在") {
		return ErrNotFound
	}
	return err
}

func (e *Engine) DriverProfiles(ctx context.Context) ([]sdlc.DriverProfile, error) {
	rows, err := e.store.SDLCDriverProfiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		return rows, nil
	}
	return []sdlc.DriverProfile{bot.BuiltinDriverProfile()}, nil
}

func (e *Engine) Drivers() []driver.Descriptor {
	return e.registry.Descriptors()
}

func (e *Engine) PromptVersion(ctx context.Context, id string) (sdlc.PromptVersion, error) {
	pv, err := e.store.SDLCPromptVersion(ctx, id)
	if err != nil {
		return sdlc.PromptVersion{}, mapNotFound(err)
	}
	return pv, nil
}

func (e *Engine) PromptVersions(ctx context.Context, templateKey string) ([]sdlc.PromptVersion, error) {
	rows, err := e.store.SDLCPromptVersions(ctx, templateKey)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []sdlc.PromptVersion{}
	}
	return rows, nil
}

func (e *Engine) DispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error) {
	events, err := e.store.SDLCDispatchEvents(ctx, dispatchID)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []sdlc.DispatchEvent{}
	}
	return events, nil
}

// Start moves an open work item into its first stage and launches the loop.
func (e *Engine) Start(ctx context.Context, id string) (sdlc.WorkItem, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.WorkItem{}, ErrClosed
	}
	if e.isActive(id) {
		return sdlc.WorkItem{}, ErrActiveRun
	}
	item, err := e.store.SDLCWorkItem(ctx, id)
	if err != nil {
		return sdlc.WorkItem{}, mapNotFound(err)
	}
	if item.Status != sdlc.StatusOpen {
		return sdlc.WorkItem{}, fmt.Errorf("%w: 当前状态为 %s", ErrInvalidState, item.Status)
	}
	wf, err := e.resolveWorkflow(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	item.Status = sdlc.StatusInProgress
	item.CurrentStage = wf.Start
	item.Error = ""
	item, err = e.store.UpdateWorkItem(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	e.publish("work_item", item.ID, item)
	if err := e.launchLocked(id); err != nil {
		return sdlc.WorkItem{}, err
	}
	return item, nil
}

// Retry re-launches a blocked work item from its current stage.
func (e *Engine) Retry(ctx context.Context, id string) (sdlc.WorkItem, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.WorkItem{}, ErrClosed
	}
	if e.isActive(id) {
		return sdlc.WorkItem{}, ErrActiveRun
	}
	item, err := e.store.SDLCWorkItem(ctx, id)
	if err != nil {
		return sdlc.WorkItem{}, mapNotFound(err)
	}
	if item.Status != sdlc.StatusBlocked {
		return sdlc.WorkItem{}, fmt.Errorf("%w: 只有阻塞的工作项可以重试", ErrInvalidState)
	}
	wf, err := e.resolveWorkflow(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	if _, ok := wf.Stage(item.CurrentStage); !ok {
		item.CurrentStage = wf.Start
	}
	item.Status = sdlc.StatusInProgress
	item.Error = ""
	item, err = e.store.UpdateWorkItem(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	e.publish("work_item", item.ID, item)
	if err := e.launchLocked(id); err != nil {
		return sdlc.WorkItem{}, err
	}
	return item, nil
}

// Cancel stops an active dispatch (including its process group) or cancels a
// waiting/open/blocked work item directly.
func (e *Engine) Cancel(ctx context.Context, id string) (sdlc.WorkItem, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	item, err := e.store.SDLCWorkItem(ctx, id)
	if err != nil {
		return sdlc.WorkItem{}, mapNotFound(err)
	}
	if item.Status == sdlc.StatusDone {
		return sdlc.WorkItem{}, fmt.Errorf("%w: 已完成的工作项不能取消", ErrInvalidState)
	}
	if item.Status == sdlc.StatusCanceled {
		return item, nil
	}
	if entry, ok := e.activeEntry(id); ok {
		entry.cancel(ErrUserCancel)
		<-entry.done
		item, err = e.store.SDLCWorkItem(ctx, id)
		if err != nil {
			return sdlc.WorkItem{}, mapNotFound(err)
		}
		return item, nil
	}
	now := time.Now().UTC()
	if item.Status == sdlc.StatusWaitingApproval {
		gates, gerr := e.store.SDLCGates(ctx, id)
		if gerr == nil {
			for _, g := range gates {
				if g.Status != sdlc.GatePending {
					continue
				}
				g.Status = sdlc.GateCanceled
				g.DecidedAt = &now
				if updated, uerr := e.store.UpdateGate(ctx, g); uerr == nil {
					g = updated
				}
				e.publish("gate", id, g)
				if runs, rerr := e.store.SDLCStageRuns(ctx, id); rerr == nil {
					for _, sr := range runs {
						if sr.ID != g.StageRunID {
							continue
						}
						sr.Status = sdlc.StageCanceled
						sr.Error = "用户取消"
						sr.CompletedAt = &now
						if updated, uerr := e.store.UpdateStageRun(ctx, sr); uerr == nil {
							sr = updated
						}
						e.publish("stage_run", id, sr)
					}
				}
			}
		}
	}
	item.Status = sdlc.StatusCanceled
	item.Error = ""
	item.CompletedAt = &now
	item, err = e.store.UpdateWorkItem(ctx, item)
	if err != nil {
		return sdlc.WorkItem{}, err
	}
	e.publish("work_item", item.ID, item)
	return item, nil
}

// DecideGate applies a human release decision. Approval finishes the work
// item; rejection sends it back according to the release stage transitions.
func (e *Engine) DecideGate(ctx context.Context, gateID string, approve bool, note, by string) (sdlc.Gate, error) {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	if e.isClosed() {
		return sdlc.Gate{}, ErrClosed
	}
	gate, err := e.store.SDLCGate(ctx, gateID)
	if err != nil {
		return sdlc.Gate{}, mapNotFound(err)
	}
	if gate.Status != sdlc.GatePending {
		return sdlc.Gate{}, fmt.Errorf("%w: 门禁已处理", ErrInvalidState)
	}
	item, err := e.store.SDLCWorkItem(ctx, gate.WorkItemID)
	if err != nil {
		return sdlc.Gate{}, mapNotFound(err)
	}
	if item.Status != sdlc.StatusWaitingApproval {
		return sdlc.Gate{}, fmt.Errorf("%w: 工作项不在等待审批状态", ErrInvalidState)
	}
	wf, err := e.resolveWorkflow(ctx, item)
	if err != nil {
		return sdlc.Gate{}, err
	}
	def, ok := wf.Stage(gate.Stage)
	if !ok {
		return sdlc.Gate{}, fmt.Errorf("%w: 阶段 %s 不存在", ErrInvalidState, gate.Stage)
	}
	outcome := sdlc.OutcomePass
	gateStatus := sdlc.GateApproved
	if !approve {
		outcome = sdlc.OutcomeRejected
		gateStatus = sdlc.GateRejected
	}
	target, ok := wf.Next(def, outcome)
	if !ok {
		return sdlc.Gate{}, fmt.Errorf("%w: 阶段 %s 不支持 %s", ErrInvalidState, gate.Stage, outcome)
	}
	now := time.Now().UTC()
	gate.Status = gateStatus
	gate.DecisionNote = strings.TrimSpace(note)
	gate.DecidedBy = strings.TrimSpace(by)
	if gate.DecidedBy == "" {
		gate.DecidedBy = "user"
	}
	gate.DecidedAt = &now
	gate, err = e.store.UpdateGate(ctx, gate)
	if err != nil {
		return sdlc.Gate{}, err
	}
	e.publish("gate", gate.WorkItemID, gate)

	if runs, rerr := e.store.SDLCStageRuns(ctx, item.ID); rerr == nil {
		for _, sr := range runs {
			if sr.ID != gate.StageRunID {
				continue
			}
			sr.Status = sdlc.StageCompleted
			sr.Outcome = string(outcome)
			sr.CompletedAt = &now
			if sr.Summary == "" {
				sr.Summary = strings.TrimSpace(note)
			}
			if updated, uerr := e.store.UpdateStageRun(ctx, sr); uerr == nil {
				sr = updated
			}
			e.publish("stage_run", item.ID, sr)
			break
		}
	}

	content := "发布审批通过"
	if !approve {
		content = "发布审批被拒绝"
		if gate.DecisionNote != "" {
			content += "：" + gate.DecisionNote
		}
	}
	e.addInbox(ctx, item.ID, "human", string(def.Role), "gate_decision", content, map[string]any{
		"gate_id": gate.ID, "stage": string(gate.Stage), "outcome": string(outcome), "note": gate.DecisionNote,
	})

	if target == sdlc.StageDone {
		item.Status = sdlc.StatusDone
		item.CurrentStage = sdlc.StageDone
		item.Error = ""
		item.CompletedAt = &now
		item, err = e.store.UpdateWorkItem(ctx, item)
		if err != nil {
			return sdlc.Gate{}, err
		}
		e.publish("work_item", item.ID, item)
		return gate, nil
	}

	item.Status = sdlc.StatusInProgress
	item.CurrentStage = target
	item.Error = ""
	item.CompletedAt = nil
	item, err = e.store.UpdateWorkItem(ctx, item)
	if err != nil {
		return sdlc.Gate{}, err
	}
	e.publish("work_item", item.ID, item)
	if err := e.launchLocked(item.ID); err != nil {
		return sdlc.Gate{}, err
	}
	return gate, nil
}

// Shutdown cancels all active runs with ErrShutdown and waits for them to
// persist their interrupted state.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.activeMu.Lock()
	if e.closed {
		e.activeMu.Unlock()
		return nil
	}
	e.closed = true
	entries := make([]*activeEntry, 0, len(e.active))
	for _, entry := range e.active {
		entries = append(entries, entry)
	}
	e.activeMu.Unlock()
	for _, entry := range entries {
		entry.cancel(ErrShutdown)
	}
	for _, entry := range entries {
		select {
		case <-entry.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (e *Engine) isClosed() bool {
	e.activeMu.Lock()
	defer e.activeMu.Unlock()
	return e.closed
}

func (e *Engine) activeEntry(id string) (*activeEntry, bool) {
	e.activeMu.Lock()
	defer e.activeMu.Unlock()
	entry, ok := e.active[id]
	return entry, ok
}

func (e *Engine) isActive(id string) bool {
	_, ok := e.activeEntry(id)
	return ok
}

func (e *Engine) clearActive(id string, entry *activeEntry) {
	e.activeMu.Lock()
	if e.active[id] == entry {
		delete(e.active, id)
	}
	e.activeMu.Unlock()
}

// launchLocked starts the work item loop. Caller must hold opMu.
func (e *Engine) launchLocked(id string) error {
	ctx, cancel := context.WithCancelCause(context.Background())
	entry := &activeEntry{cancel: cancel, done: make(chan struct{})}
	e.activeMu.Lock()
	if e.closed {
		e.activeMu.Unlock()
		cancel(ErrShutdown)
		return ErrClosed
	}
	if _, exists := e.active[id]; exists {
		e.activeMu.Unlock()
		cancel(nil)
		return ErrActiveRun
	}
	e.active[id] = entry
	e.activeMu.Unlock()
	go func() {
		defer func() {
			e.clearActive(id, entry)
			close(entry.done)
		}()
		e.runLoop(ctx, id)
	}()
	return nil
}

func (e *Engine) publish(kind, workItemID string, data any) {
	if e.hub == nil {
		return
	}
	e.hub.Publish(Event{Type: kind, WorkItemID: workItemID, Data: data})
}

func (e *Engine) resolveWorkflowByKey(ctx context.Context, key string) (sdlc.Workflow, error) {
	if templates, err := e.store.SDLCWorkflowTemplates(ctx); err == nil {
		for _, t := range templates {
			if t.Key == key {
				return t.Workflow, nil
			}
		}
	}
	if wf, ok := sdlc.WorkflowByKey(key); ok {
		return wf, nil
	}
	return sdlc.Workflow{}, fmt.Errorf("%w: 未知工作流 %q", ErrInvalidInput, key)
}

func (e *Engine) resolveWorkflow(ctx context.Context, item sdlc.WorkItem) (sdlc.Workflow, error) {
	if item.WorkflowKey != "" {
		if wf, err := e.resolveWorkflowByKey(ctx, item.WorkflowKey); err == nil {
			return wf, nil
		}
	}
	if wf, ok := sdlc.WorkflowForType(item.Type); ok {
		return wf, nil
	}
	if item.WorkflowKey != "" {
		return e.resolveWorkflowByKey(ctx, item.WorkflowKey)
	}
	return sdlc.Workflow{}, fmt.Errorf("%w: 工作项没有可用工作流", ErrInvalidState)
}

func (e *Engine) resolveBot(ctx context.Context, role sdlc.BotRole) (sdlc.Bot, error) {
	bots, err := e.store.SDLCBots(ctx)
	if err == nil && len(bots) > 0 {
		for _, b := range bots {
			if b.Role == role && b.Enabled {
				return b, nil
			}
		}
		return sdlc.Bot{}, fmt.Errorf("没有启用的角色 %s Bot", role)
	}
	if b, ok := bot.BotForRole(role); ok {
		return b, nil
	}
	return sdlc.Bot{}, fmt.Errorf("没有可用角色 %s 的 Bot", role)
}

// appendBuiltinKBSkill gives every SDLC stage the built-in KB skill when it is
// registered, unless the bot already bound that key. Missing rows/files are
// skipped so older databases and unit-test stores keep running.
func (e *Engine) appendBuiltinKBSkill(ctx context.Context, keys []string, skills []driver.Skill, refs []prompt.SkillRef) ([]driver.Skill, []prompt.SkillRef) {
	return e.appendBuiltinSkill(ctx, driver.SilphiumKBSkillKey, keys, skills, refs)
}

// appendBuiltinRepoSkill gives every SDLC stage the built-in repo-map skill
// when it is registered, unless the bot already bound that key.
// appendBuiltinDBSkill gives every SDLC stage the built-in database skill
// when it is installed, so agents see the db tools alongside KB and repo-map.
func (e *Engine) appendBuiltinDBSkill(ctx context.Context, keys []string, skills []driver.Skill, refs []prompt.SkillRef) ([]driver.Skill, []prompt.SkillRef) {
	return e.appendBuiltinSkill(ctx, driver.SilphiumDBSkillKey, keys, skills, refs)
}

func (e *Engine) appendBuiltinRepoSkill(ctx context.Context, keys []string, skills []driver.Skill, refs []prompt.SkillRef) ([]driver.Skill, []prompt.SkillRef) {
	return e.appendBuiltinSkill(ctx, driver.SilphiumRepoSkillKey, keys, skills, refs)
}

func (e *Engine) appendBuiltinSkill(ctx context.Context, skillKey string, keys []string, skills []driver.Skill, refs []prompt.SkillRef) ([]driver.Skill, []prompt.SkillRef) {
	for _, key := range keys {
		if key == skillKey {
			return skills, refs
		}
	}
	sk, err := e.store.SDLCSkill(ctx, skillKey)
	if err != nil {
		return skills, refs
	}
	dir := strings.TrimSpace(sk.Path)
	if dir == "" {
		return skills, refs
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		return skills, refs
	}
	skills = append(skills, driver.Skill{Key: sk.Key, Dir: dir})
	refs = append(refs, prompt.SkillRef{Key: sk.Key, Name: sk.Name, Description: sk.Description, Path: dir})
	return skills, refs
}

func (e *Engine) resolveBotSkills(ctx context.Context, keys []string) ([]driver.Skill, []prompt.SkillRef, error) {
	skills := make([]driver.Skill, 0, len(keys))
	refs := make([]prompt.SkillRef, 0, len(keys))
	for _, key := range keys {
		sk, err := e.store.SDLCSkill(ctx, key)
		if err != nil {
			return nil, nil, fmt.Errorf("技能 %q 不存在", key)
		}
		dir := strings.TrimSpace(sk.Path)
		if dir == "" {
			return nil, nil, fmt.Errorf("技能 %q 未安装到本地库", key)
		}
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
			return nil, nil, fmt.Errorf("技能 %q 文件不可用: %w", key, err)
		}
		skills = append(skills, driver.Skill{Key: key, Dir: dir})
		name := sk.Name
		if name == "" {
			name = key
		}
		refs = append(refs, prompt.SkillRef{Key: key, Name: name, Description: sk.Description, Path: dir})
	}
	return skills, refs, nil
}

func (e *Engine) resolveDriverProfile(ctx context.Context, key string) (sdlc.DriverProfile, error) {
	if key == "" {
		key = "qodercn"
	}
	profile, err := e.store.SDLCDriverProfile(ctx, key)
	if err == nil {
		return profile, nil
	}
	builtin := bot.BuiltinDriverProfile()
	if builtin.Key == key {
		return builtin, nil
	}
	return sdlc.DriverProfile{}, fmt.Errorf("driver profile %q 不存在: %w", key, err)
}

func (e *Engine) runLoop(ctx context.Context, workItemID string) {
	for {
		if ctx.Err() != nil {
			e.settleInterruption(context.Background(), workItemID)
			return
		}
		pctx := context.WithoutCancel(ctx)
		item, err := e.store.SDLCWorkItem(pctx, workItemID)
		if err != nil {
			return
		}
		wf, err := e.resolveWorkflow(pctx, item)
		if err != nil {
			e.blockItem(pctx, workItemID, "解析工作流失败: "+err.Error())
			return
		}
		def, ok := wf.Stage(item.CurrentStage)
		if !ok {
			def, ok = wf.Stage(wf.Start)
			if !ok {
				e.blockItem(pctx, workItemID, "工作流没有可用起始阶段")
				return
			}
		}
		switch e.runStage(ctx, item, wf, def) {
		case resultContinue:
			continue
		default:
			return
		}
	}
}

type stageResult int

const (
	resultContinue stageResult = iota
	resultDone
	resultBlocked
	resultWaitingGate
	resultStopped
)

// settleInterruption handles cancellation that arrived between stages or
// before a driver was launched.
func (e *Engine) settleInterruption(ctx context.Context, workItemID string) {
	pctx := context.WithoutCancel(ctx)
	cause := context.Cause(ctx)
	item, err := e.store.SDLCWorkItem(pctx, workItemID)
	if err != nil || item.Status.Terminal() {
		return
	}
	now := time.Now().UTC()
	if errors.Is(cause, ErrShutdown) {
		item.Status = sdlc.StatusBlocked
		item.Error = "服务已停止，任务中断，可重试"
	} else {
		item.Status = sdlc.StatusCanceled
		item.Error = ""
		item.CompletedAt = &now
	}
	updated, uerr := e.store.UpdateWorkItem(pctx, item)
	if uerr == nil {
		e.publish("work_item", item.ID, updated)
	}
}

func (e *Engine) blockItem(ctx context.Context, workItemID, message string) {
	item, err := e.store.SDLCWorkItem(ctx, workItemID)
	if err != nil {
		return
	}
	item.Status = sdlc.StatusBlocked
	item.Error = message
	updated, uerr := e.store.UpdateWorkItem(ctx, item)
	if uerr == nil {
		e.publish("work_item", item.ID, updated)
	}
}

func (e *Engine) runStage(ctx context.Context, item sdlc.WorkItem, wf sdlc.Workflow, def sdlc.StageDefinition) stageResult {
	pctx := context.WithoutCancel(ctx)
	now := time.Now().UTC()

	runs, err := e.store.SDLCStageRuns(pctx, item.ID)
	if err != nil {
		e.blockItem(pctx, item.ID, "读取阶段记录失败: "+err.Error())
		return resultBlocked
	}
	attempt := 1
	for _, r := range runs {
		if r.Stage == def.Stage {
			attempt++
		}
	}

	started := now
	sr := sdlc.StageRun{
		WorkItemID: item.ID, Stage: def.Stage, Attempt: attempt, Role: def.Role,
		Status: sdlc.StageRunning, CreatedAt: now, StartedAt: &started,
	}
	sr, err = e.store.CreateStageRun(pctx, sr)
	if err != nil {
		e.blockItem(pctx, item.ID, "创建阶段运行失败: "+err.Error())
		return resultBlocked
	}
	e.publish("stage_run", item.ID, sr)

	task := sdlc.Task{
		WorkItemID: item.ID, StageRunID: sr.ID, Title: def.TaskTitle,
		Role: def.Role, Status: sdlc.TaskInProgress,
	}
	task, err = e.store.CreateTask(pctx, task)
	if err != nil {
		e.abortStage(pctx, item, sr, sdlc.Task{}, "", "创建任务失败: "+err.Error())
		return resultBlocked
	}
	e.publish("task", item.ID, task)

	item.Status = sdlc.StatusInProgress
	item.CurrentStage = def.Stage
	item.Error = ""
	item.CompletedAt = nil
	if updated, uerr := e.store.UpdateWorkItem(pctx, item); uerr == nil {
		item = updated
		e.publish("work_item", item.ID, item)
	} else {
		e.abortStage(pctx, item, sr, task, "", "更新工作项失败: "+uerr.Error())
		return resultBlocked
	}

	b, err := e.resolveBot(pctx, def.Role)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "解析 Bot 失败: "+err.Error())
		return resultBlocked
	}
	profile, err := e.resolveDriverProfile(pctx, b.DriverProfileKey)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "解析 Driver Profile 失败: "+err.Error())
		return resultBlocked
	}
	drv, err := e.registry.Get(profile.Driver)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "未注册 Agent Driver: "+profile.Driver)
		return resultBlocked
	}
	if err := checkWorkspace(item.Workspace); err != nil {
		e.abortStage(pctx, item, sr, task, "", err.Error())
		return resultBlocked
	}

	skills, skillRefs, err := e.resolveBotSkills(pctx, b.SkillKeys)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "解析 Bot 技能失败: "+err.Error())
		return resultBlocked
	}
	skills, skillRefs = e.appendBuiltinKBSkill(pctx, b.SkillKeys, skills, skillRefs)
	skills, skillRefs = e.appendBuiltinRepoSkill(pctx, b.SkillKeys, skills, skillRefs)
	skills, skillRefs = e.appendBuiltinDBSkill(pctx, b.SkillKeys, skills, skillRefs)
	mcp, err := e.resolveMCP(pctx)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "解析 MCP 工具失败: "+err.Error())
		return resultBlocked
	}
	snap, layers, err := e.buildPrompt(pctx, item, wf, def, b, attempt, sr, task, skillRefs)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "构建提示词失败: "+err.Error())
		return resultBlocked
	}
	pv, err := e.store.SavePromptVersion(pctx,
		"sdlc/"+wf.Key+"/"+string(def.Stage),
		wf.Name+" / "+def.Name,
		"SDLC 阶段提示词："+def.Name,
		sdlc.PromptVersion{Hash: snap.Hash, Text: snap.Rendered, Layers: layers},
	)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "保存提示词版本失败: "+err.Error())
		return resultBlocked
	}

	resumeSession := ""
	if dispatches, derr := e.store.SDLCDispatches(pctx, item.ID); derr == nil {
		for _, prev := range dispatches {
			if prev.Stage == def.Stage && prev.DriverKey == profile.Driver && prev.SessionID != "" {
				resumeSession = prev.SessionID
			}
		}
	}

	d := sdlc.Dispatch{
		WorkItemID: item.ID, StageRunID: sr.ID, TaskID: task.ID, BotID: b.ID,
		BotKey: b.Key, BotRole: b.Role, DriverKey: profile.Driver, WorkflowKey: wf.Key,
		Stage: def.Stage, Status: sdlc.DispatchRunning, SessionID: resumeSession,
		Model: profile.Model, PermissionMode: profile.PermissionMode, Cwd: item.Workspace,
		PromptVersionID: pv.ID, PromptHash: snap.Hash, PromptText: snap.Rendered,
		CreatedAt: now, StartedAt: now,
	}
	d, err = e.store.CreateDispatch(pctx, d)
	if err != nil {
		e.abortStage(pctx, item, sr, task, "", "创建派发失败: "+err.Error())
		return resultBlocked
	}
	e.publish("dispatch", item.ID, d)

	timeoutSeconds := profile.TimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = 1800
	}
	events, err := drv.Run(ctx, driver.Request{
		Prompt: snap.Rendered, Cwd: item.Workspace, SessionID: resumeSession,
		Model: profile.Model, PermissionMode: profile.PermissionMode,
		AllowedTools: b.AllowedTools, Skills: skills, MCP: mcp, ConfigScope: b.Key,
		Actor: driver.Actor{
			BotKey: b.Key, WorkItemID: item.ID, StageRunID: sr.ID, DispatchID: d.ID,
		},
		Timeout: time.Duration(timeoutSeconds) * time.Second,
	})
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return e.handleStop(pctx, item, sr, task, d, cause, resumeSession, nil, "")
		}
		msg := "启动 Agent Driver 失败: " + err.Error()
		d.Status = sdlc.DispatchFailed
		d.Error = msg
		d.CompletedAt = &now
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
		return e.failRun(pctx, item, sr, task, msg)
	}

	var (
		finalStatus driver.RunStatus
		finalErr    string
		eventErr    string
		resultText  strings.Builder
		textBuf     strings.Builder
		deltaBuf    strings.Builder
		usage       map[string]any
		sessionID   = resumeSession
	)
	for ev := range events {
		payload, _ := json.Marshal(ev)
		stored, aerr := e.store.AppendDispatchEvent(pctx, sdlc.DispatchEvent{
			DispatchID: d.ID, WorkItemID: item.ID, Type: string(ev.Type),
			Payload: payload, CreatedAt: time.Now().UTC(),
		})
		if aerr == nil {
			e.publish("dispatch_event", item.ID, stored)
		}
		switch ev.Type {
		case driver.EventSession:
			if ev.SessionID != "" {
				sessionID = ev.SessionID
			}
		case driver.EventTextDelta:
			deltaBuf.WriteString(ev.Text)
		case driver.EventText:
			if textBuf.Len() > 0 {
				textBuf.WriteByte('\n')
			}
			textBuf.WriteString(ev.Text)
		case driver.EventResult:
			if ev.Text != "" {
				resultText.Reset()
				resultText.WriteString(ev.Text)
			}
			if ev.Status != "" {
				finalStatus = ev.Status
			}
			if ev.Error != "" {
				finalErr = ev.Error
			}
			if ev.SessionID != "" {
				sessionID = ev.SessionID
			}
			if ev.Usage != nil {
				usage = ev.Usage
			}
		case driver.EventError:
			if ev.Error != "" {
				eventErr = ev.Error
			}
		case driver.EventRunFinished:
			if ev.Status != "" {
				finalStatus = ev.Status
			}
			if ev.Error != "" {
				finalErr = ev.Error
			}
			if ev.SessionID != "" {
				sessionID = ev.SessionID
			}
			if ev.Usage != nil {
				usage = ev.Usage
			}
		}
	}

	cause := context.Cause(ctx)
	if cause != nil && (errors.Is(cause, ErrUserCancel) || errors.Is(cause, ErrShutdown)) {
		return e.handleStop(pctx, item, sr, task, d, cause, sessionID, usage, finalErr)
	}
	if finalErr == "" {
		finalErr = eventErr
	}

	outputText := strings.TrimSpace(resultText.String())
	if outputText == "" {
		outputText = strings.TrimSpace(textBuf.String())
	}
	if outputText == "" {
		outputText = strings.TrimSpace(deltaBuf.String())
	}

	finished := time.Now().UTC()
	d.SessionID = sessionID
	d.Model = profile.Model
	d.Cwd = item.Workspace
	d.Usage = usage
	d.CompletedAt = &finished

	switch finalStatus {
	case driver.RunCanceled:
		if cause != nil {
			return e.handleStop(pctx, item, sr, task, d, cause, sessionID, usage, finalErr)
		}
		d.Status = sdlc.DispatchCanceled
		d.Error = "Agent 运行被取消"
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
		return e.failRun(pctx, item, sr, task, d.Error)
	case driver.RunTimeout:
		msg := "Agent 运行超时"
		if strings.TrimSpace(finalErr) != "" {
			msg = finalErr
		}
		d.Status = sdlc.DispatchTimeout
		d.Error = msg
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
		return e.failRun(pctx, item, sr, task, msg)
	case driver.RunFailed, "":
		msg := strings.TrimSpace(finalErr)
		if msg == "" {
			msg = "Agent 运行失败"
		}
		d.Status = sdlc.DispatchFailed
		d.Error = msg
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
		return e.failRun(pctx, item, sr, task, msg)
	case driver.RunCompleted:
		d.Status = sdlc.DispatchCompleted
		d.Error = ""
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
	default:
		msg := fmt.Sprintf("Agent 返回未知状态 %q", finalStatus)
		d.Status = sdlc.DispatchFailed
		d.Error = msg
		if updated, uerr := e.store.UpdateDispatch(pctx, d); uerr == nil {
			d = updated
			e.publish("dispatch", item.ID, d)
		}
		return e.failRun(pctx, item, sr, task, msg)
	}

	// Persist raw output for trace before contract validation.
	if _, aerr := e.store.CreateArtifact(pctx, sdlc.Artifact{
		WorkItemID: item.ID, StageRunID: sr.ID, Kind: "output_raw",
		Name: "模型原始输出", Content: outputText, CreatedAt: time.Now().UTC(),
	}); aerr == nil {
		// Fetching the saved artifact again is unnecessary; publish a copy
		// from the input shape with an empty ID is avoided by re-reading list.
		if arts, lerr := e.store.SDLCArtifacts(pctx, item.ID); lerr == nil && len(arts) > 0 {
			e.publish("artifact", item.ID, arts[len(arts)-1])
		}
	}

	schema := sdlc.StageOutputSchema(def)
	data, perr := prompt.ExtractJSON(outputText)
	if perr == nil {
		perr = prompt.ValidateJSON(data, schema)
	}
	if perr != nil {
		return e.failRun(pctx, item, sr, task, "阶段输出不符合契约: "+perr.Error())
	}
	var output map[string]any
	if jerr := json.Unmarshal(data, &output); jerr != nil {
		return e.failRun(pctx, item, sr, task, "阶段输出不是 JSON 对象: "+jerr.Error())
	}
	status, _ := output["status"].(string)
	summary, _ := output["summary"].(string)
	summary = strings.TrimSpace(summary)
	status = strings.TrimSpace(status)
	if status == "" || summary == "" {
		return e.failRun(pctx, item, sr, task, "阶段输出缺少 status 或 summary")
	}

	if art, aerr := e.store.CreateArtifact(pctx, sdlc.Artifact{
		WorkItemID: item.ID, StageRunID: sr.ID, Kind: "stage_output",
		Name: def.Name, Content: summary, Data: output, CreatedAt: time.Now().UTC(),
	}); aerr == nil {
		e.publish("artifact", item.ID, art)
	}

	if status == string(sdlc.OutcomeBlocked) {
		sr.Status = sdlc.StageFailed
		sr.Outcome = string(sdlc.OutcomeBlocked)
		sr.Summary = summary
		sr.Output = output
		sr.Error = "阶段声明阻塞：" + summary
		sr.CompletedAt = &finished
		if updated, uerr := e.store.UpdateStageRun(pctx, sr); uerr == nil {
			sr = updated
			e.publish("stage_run", item.ID, sr)
		}
		task.Status = sdlc.TaskFailed
		task.Summary = sr.Error
		if updated, uerr := e.store.UpdateTask(pctx, task); uerr == nil {
			task = updated
			e.publish("task", item.ID, task)
		}
		e.blockItem(pctx, item.ID, sr.Error)
		return resultBlocked
	}

	if def.HumanGate {
		if status != string(sdlc.OutcomePass) {
			return e.failRun(pctx, item, sr, task, "人工门禁阶段只接受 status=pass，实际为 "+status)
		}
		gateTitle := def.GateTitle
		if gateTitle == "" {
			gateTitle = "确认" + def.Name
		}
		gate := sdlc.Gate{
			WorkItemID: item.ID, StageRunID: sr.ID, Stage: def.Stage,
			Kind: sdlc.GateHuman, Status: sdlc.GatePending,
			Title: gateTitle, Description: def.GateBody,
			CreatedAt: now,
		}
		gate, err = e.store.CreateGate(pctx, gate)
		if err != nil {
			return e.failRun(pctx, item, sr, task, "创建人工门禁失败: "+err.Error())
		}
		e.publish("gate", item.ID, gate)

		sr.Status = sdlc.StageWaitingApproval
		sr.Outcome = status
		sr.Summary = summary
		sr.Output = output
		sr.CompletedAt = &finished
		if updated, uerr := e.store.UpdateStageRun(pctx, sr); uerr == nil {
			sr = updated
			e.publish("stage_run", item.ID, sr)
		}
		task.Status = sdlc.TaskDone
		task.Summary = summary
		if updated, uerr := e.store.UpdateTask(pctx, task); uerr == nil {
			task = updated
			e.publish("task", item.ID, task)
		}
		item.Status = sdlc.StatusWaitingApproval
		item.CurrentStage = def.Stage
		item.Summary = summary
		item.Error = ""
		if updated, uerr := e.store.UpdateWorkItem(pctx, item); uerr == nil {
			item = updated
			e.publish("work_item", item.ID, item)
		}
		e.addInbox(pctx, item.ID, b.Key, "human", "gate_requested", summary, map[string]any{
			"gate_id": gate.ID, "stage": string(def.Stage), "stage_run_id": sr.ID,
		})
		return resultWaitingGate
	}

	target, ok := wf.Next(def, sdlc.StageOutcome(status))
	if !ok {
		return e.failRun(pctx, item, sr, task, fmt.Sprintf("阶段 %s 不支持结果 %s", def.Stage, status))
	}

	sr.Status = sdlc.StageCompleted
	sr.Outcome = status
	sr.Summary = summary
	sr.Output = output
	sr.CompletedAt = &finished
	if updated, uerr := e.store.UpdateStageRun(pctx, sr); uerr == nil {
		sr = updated
		e.publish("stage_run", item.ID, sr)
	}
	task.Status = sdlc.TaskDone
	task.Summary = summary
	if updated, uerr := e.store.UpdateTask(pctx, task); uerr == nil {
		task = updated
		e.publish("task", item.ID, task)
	}

	if def.Stage == sdlc.StageImplementation || def.Stage == sdlc.StageRelease {
		e.captureGitDiff(pctx, item, sr)
	}

	if target == sdlc.StageDone {
		item.Status = sdlc.StatusDone
		item.CurrentStage = sdlc.StageDone
		item.Summary = summary
		item.Error = ""
		item.CompletedAt = &finished
		item, err = e.store.UpdateWorkItem(pctx, item)
		if err != nil {
			return resultBlocked
		}
		e.publish("work_item", item.ID, item)
		e.addInbox(pctx, item.ID, b.Key, "system", "completed", summary, map[string]any{
			"stage": string(def.Stage), "outcome": status,
		})
		return resultDone
	}

	recipient := "next"
	if nextDef, nok := wf.Stage(target); nok {
		recipient = string(nextDef.Role)
	}
	e.addInbox(pctx, item.ID, b.Key, recipient, "handoff", summary, map[string]any{
		"from_stage": string(def.Stage), "to_stage": string(target),
		"outcome": status, "stage_run_id": sr.ID,
	})

	item.Status = sdlc.StatusInProgress
	item.CurrentStage = target
	item.Summary = summary
	item.Error = ""
	item.CompletedAt = nil
	updated, uerr := e.store.UpdateWorkItem(pctx, item)
	if uerr != nil {
		return resultBlocked
	}
	item = updated
	e.publish("work_item", item.ID, item)
	return resultContinue
}

func (e *Engine) abortStage(ctx context.Context, item sdlc.WorkItem, sr sdlc.StageRun, task sdlc.Task, _ string, message string) {
	now := time.Now().UTC()
	sr.Status = sdlc.StageFailed
	sr.Error = message
	sr.CompletedAt = &now
	if updated, err := e.store.UpdateStageRun(ctx, sr); err == nil {
		sr = updated
		e.publish("stage_run", item.ID, sr)
	}
	if task.ID != "" {
		task.Status = sdlc.TaskFailed
		task.Summary = message
		if updated, err := e.store.UpdateTask(ctx, task); err == nil {
			task = updated
			e.publish("task", item.ID, task)
		}
	}
	item.Status = sdlc.StatusBlocked
	item.Error = message
	if updated, err := e.store.UpdateWorkItem(ctx, item); err == nil {
		item = updated
		e.publish("work_item", item.ID, item)
	}
}

func (e *Engine) failRun(ctx context.Context, item sdlc.WorkItem, sr sdlc.StageRun, task sdlc.Task, message string) stageResult {
	e.abortStage(ctx, item, sr, task, "", message)
	return resultBlocked
}

func (e *Engine) handleStop(ctx context.Context, item sdlc.WorkItem, sr sdlc.StageRun, task sdlc.Task, d sdlc.Dispatch, cause error, sessionID string, usage map[string]any, _ string) stageResult {
	now := time.Now().UTC()
	d.SessionID = sessionID
	d.Usage = usage
	d.CompletedAt = &now

	shutdown := errors.Is(cause, ErrShutdown)
	if shutdown {
		d.Status = sdlc.DispatchInterrupted
		d.Error = "服务已停止，任务中断"
	} else {
		d.Status = sdlc.DispatchCanceled
		d.Error = "用户取消"
	}
	if updated, err := e.store.UpdateDispatch(ctx, d); err == nil {
		d = updated
		e.publish("dispatch", item.ID, d)
	}

	if shutdown {
		sr.Status = sdlc.StageInterrupted
		sr.Error = "服务已停止，阶段中断"
		task.Status = sdlc.TaskFailed
		task.Summary = "服务已停止，任务中断"
	} else {
		sr.Status = sdlc.StageCanceled
		sr.Error = "用户取消"
		task.Status = sdlc.TaskCanceled
		task.Summary = "用户取消"
	}
	sr.CompletedAt = &now
	if updated, err := e.store.UpdateStageRun(ctx, sr); err == nil {
		sr = updated
		e.publish("stage_run", item.ID, sr)
	}
	if updated, err := e.store.UpdateTask(ctx, task); err == nil {
		task = updated
		e.publish("task", item.ID, task)
	}

	if shutdown {
		item.Status = sdlc.StatusBlocked
		item.Error = "服务停止，任务中断，可重试"
	} else {
		item.Status = sdlc.StatusCanceled
		item.Error = ""
		item.CompletedAt = &now
	}
	if updated, err := e.store.UpdateWorkItem(ctx, item); err == nil {
		item = updated
		e.publish("work_item", item.ID, item)
	}
	return resultStopped
}

func (e *Engine) addInbox(ctx context.Context, workItemID, from, to, kind, content string, data map[string]any) {
	msg, err := e.store.CreateInboxMessage(ctx, sdlc.InboxMessage{
		WorkItemID: workItemID, From: from, To: to, Kind: kind,
		Content: content, Data: data, CreatedAt: time.Now().UTC(),
	})
	if err == nil {
		e.publish("inbox", workItemID, msg)
	}
}

func checkWorkspace(workspace string) error {
	if strings.TrimSpace(workspace) == "" {
		return fmt.Errorf("工作项未绑定工作区")
	}
	info, err := os.Stat(workspace)
	if err != nil {
		return fmt.Errorf("工作区不可用: %v", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("工作区不是目录: %s", workspace)
	}
	return nil
}
