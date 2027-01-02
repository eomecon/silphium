package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/dbtool"
	"github.com/eomecon/silphium/internal/debuglog"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/driver/qodercn"
	"github.com/eomecon/silphium/internal/events"
	"github.com/eomecon/silphium/internal/gateway"
	"github.com/eomecon/silphium/internal/integrations"
	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/ops"
	"github.com/eomecon/silphium/internal/orchestrator"
	"github.com/eomecon/silphium/internal/repomap"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/triage"
)

func runGateway(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium gateway <start|stop|status|restart|reload|run|providers|tokens>")
	}

	switch args[0] {
	case "run":
		return runGatewayServer(args[1:])
	case "providers":
		return runGatewayProviders(args[1:])
	case "tokens":
		return runGatewayTokens(args[1:])
	case "start", "stop", "status", "restart", "reload":
		// service-managed commands
	default:
		return fmt.Errorf("unknown command: %s", args[0])
	}

	// Load configuration
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	if args[0] == "start" || args[0] == "restart" {
		if err := applyGatewayStartFlags(args[0], cfg, args[1:]); err != nil {
			return err
		}
	}

	svc := service.NewGatewayService(cfg)

	switch args[0] {
	case "start":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Handle signals
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			cancel()
		}()

		return svc.Start(ctx)

	case "stop":
		return svc.Stop()

	case "status":
		status, err := svc.Status()
		if err != nil {
			return fmt.Errorf("get status: %w", err)
		}

		fmt.Printf("Status: %s\n", status.Message)
		if status.Running {
			fmt.Printf("PID: %d\n", status.PID)
			for k, v := range status.Details {
				fmt.Printf("%s: %s\n", k, v)
			}
		}
		return nil

	case "restart":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			cancel()
		}()

		return svc.Restart(ctx)

	case "reload":
		return svc.Reload()
	}
	return nil
}

// runGatewayServer runs the gateway HTTP server in the foreground. It is what
// `silphium gateway start` spawns as a background child process.
func runGatewayServer(args []string) error {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	fs := flag.NewFlagSet("gateway run", flag.ContinueOnError)
	host := fs.String("host", cfg.Gateway.Host, "listen host")
	port := fs.Int("port", cfg.Gateway.Port, "listen port")
	compress := fs.Bool("compress", cfg.Gateway.Compress, "enable tool output compression")
	compressMin := fs.Int("compress-min", cfg.Gateway.CompressMin, "minimum chars to compress")
	compressKeep := fs.Int("compress-keep", cfg.Gateway.CompressKeep, "number of recent tool results to keep")

	if err := fs.Parse(args); err != nil {
		return err
	}

	gwCfg := &service.GatewayConfig{
		Host:         *host,
		Port:         *port,
		Compress:     *compress,
		CompressMin:  *compressMin,
		CompressKeep: *compressKeep,
		DefaultModel: cfg.Gateway.DefaultModel,
		AutoRoute:    cfg.Gateway.AutoRoute,
		LogFile:      cfg.Gateway.LogFile,
		Token:        cfg.Gateway.Token,
		Auth:         cfg.Gateway.Auth,
		URL:          cfg.Gateway.URL,
		Providers:    cfg.Gateway.Providers,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := gateway.NewServer(gwCfg)
	// Remote clients route their database RPCs through the gateway so their
	// sessions, memory, compaction and audit rows live in this host's database.
	srv.SetDBProxy(gateway.DBProxyConfig{
		Endpoint:  cfg.DB.Bind,
		Username:  cfg.DB.User,
		Password:  cfg.DB.Pass,
		Namespace: cfg.DB.NS,
		Database:  cfg.DB.DB,
	})

	if db := attachUsageStore(ctx, srv, cfg); db != nil {
		chatCore := srv.BuildChatCore()
		memOpts := memoryOptions(cfg)
		memSvc := memory.New(db, memOpts...)
		srv.SetChatDeps(db, chatCore, memSvc)
		srv.SetChatExtractor(srv.BuildChatExtractor())
		srv.SetChatAgent(qodercn.New(""))
		kbSvc := kb.New(db, memOpts...)
		srv.SetKB(kbSvc)
		startKBMaintainer(ctx, kbSvc, cfg.KB.Maintain)
		if err := db.EnsureBuiltinKBMCPServer(ctx, kbMCPCommand()); err != nil {
			fmt.Printf("gateway: silphium-kb MCP server registration skipped (%v)\n", err)
		}
		if skillDir, err := kb.BuiltinSkillDir(filepath.Join(service.HomeDir(), ".silphium", "skills")); err != nil {
			fmt.Printf("gateway: silphium-kb skill files skipped (%v)\n", err)
		} else if err := db.EnsureBuiltinKBSkill(ctx, skillDir); err != nil {
			fmt.Printf("gateway: silphium-kb skill registration skipped (%v)\n", err)
		}
		if err := db.EnsureBuiltinRepoMCPServer(ctx, kbMCPCommand()); err != nil {
			fmt.Printf("gateway: silphium-repo MCP server registration skipped (%v)\n", err)
		}
		if skillDir, err := repomap.BuiltinSkillDir(filepath.Join(service.HomeDir(), ".silphium", "skills")); err != nil {
			fmt.Printf("gateway: silphium-repo skill files skipped (%v)\n", err)
		} else if err := db.EnsureBuiltinRepoSkill(ctx, skillDir); err != nil {
			fmt.Printf("gateway: silphium-repo skill registration skipped (%v)\n", err)
		}
		if err := db.EnsureBuiltinDBMCPServer(ctx, kbMCPCommand()); err != nil {
			fmt.Printf("gateway: silphium-db MCP server registration skipped (%v)\n", err)
		}
		if skillDir, err := dbtool.BuiltinSkillDir(filepath.Join(service.HomeDir(), ".silphium", "skills")); err != nil {
			fmt.Printf("gateway: silphium-db skill files skipped (%v)\n", err)
		} else if err := db.EnsureBuiltinDBSkill(ctx, skillDir); err != nil {
			fmt.Printf("gateway: silphium-db skill registration skipped (%v)\n", err)
		}
		if engine := attachSDLC(ctx, srv, db); engine != nil {
			defer func() {
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := engine.Shutdown(sctx); err != nil {
					fmt.Printf("gateway: SDLC shutdown: %v\n", err)
				}
			}()
		}
		if engine := attachOps(ctx, srv, db); engine != nil {
			defer func() {
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := engine.Shutdown(sctx); err != nil {
					fmt.Printf("gateway: ops shutdown: %v\n", err)
				}
			}()
		}
		accessSvc := attachAccess(ctx, srv, db)
		if accessSvc != nil {
			defer accessSvc.Shutdown()
		}
		cmdbSvc := attachCMDB(srv, db, accessSvc)
		if cmdbSvc != nil {
			// gateway.bailian_usage_secret_ref resolves through the CMDB
			// execution path; access targets keep using the link-scoped one.
			srv.SetBailianUsageSecretReader(cmdbSvc.ResolveSecretForFeature)
			if accessSvc != nil {
				// cmdb://<ci-key>/<name> secret_ref values resolve at execution time
				// only for access targets linked to that CI.
				accessSvc.SetCMDBSecretResolver(func(ctx context.Context, ciKey, name, targetKey string) (string, error) {
					return cmdbSvc.ResolveSecretForTarget(ctx, ciKey, name, targetKey)
				})
			}
		}
		// IM 按会话聚合修订（2027-01-01）：首次启动时清空按旧规则（一条消息一个
		// 事件）记下的账本与由它们产生的研判 / 结案；有标记则跳过（只清一次）。
		if err := events.NewStore(db).ClearLegacyLedger(ctx, time.Now()); err != nil {
			fmt.Printf("gateway: 清空旧事件账本失败（不影响启动）: %v\n", err)
		}
		// 事件研判先建：它只读事件账本表，并作为 events 的入账回调登记。
		triageSvc := attachTriage(srv, db, cfg, memSvc, kbSvc, cmdbSvc)
		var eventsSvc *events.Service
		if cfg.Events.Enabled {
			eventsSvc = attachEvents(srv, db, cfg, triageSvc)
		}
		attachIntegrations(srv, cfg, eventsSvc)
		srv.SetRepoProjects(db, cfg.Repo)
		defer func() {
			cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = db.Close(cctx)
		}()
	}

	// `silphium gateway reload` sends SIGHUP on Unix. Without a handler the
	// default action terminates the process, so trap it and hot-reload the
	// config. Windows has no SIGHUP; there reload restarts the service.
	if sigs := gatewayReloadSignals(); len(sigs) > 0 {
		sighup := make(chan os.Signal, 1)
		signal.Notify(sighup, sigs...)
		defer signal.Stop(sighup)
		go func() {
			for range sighup {
				reloadGatewayFromFile(srv)
			}
		}()
	}

	return srv.Start(ctx)
}

// attachUsageStore connects the gateway to SurrealDB for 30-day usage history.
// Persistence is best-effort: if the database or schema is unavailable, the
// gateway keeps serving with in-memory stats only.
func attachUsageStore(ctx context.Context, srv *gateway.Server, cfg *service.Config) *store.Store {
	storeCfg := store.Config{
		Endpoint:  "ws://" + cfg.DB.Bind,
		Username:  cfg.DB.User,
		Password:  cfg.DB.Pass,
		Namespace: cfg.DB.NS,
		Database:  cfg.DB.DB,
	}
	db, err := store.Open(ctx, storeCfg)
	if err != nil {
		fmt.Printf("gateway: usage history disabled (open db: %v); run `silphium db schema` after starting the database\n", err)
		return nil
	}
	if _, err := db.ApplySchema(ctx); err != nil {
		fmt.Printf("gateway: usage history disabled (apply schema: %v); run `silphium db schema`\n", err)
		_ = db.Close(ctx)
		return nil
	}
	if err := srv.SetUsageStore(ctx, db); err != nil {
		fmt.Printf("gateway: usage history disabled (load history: %v)\n", err)
		_ = db.Close(ctx)
		return nil
	}
	if err := srv.SetRouteEventStore(ctx, db); err != nil {
		fmt.Printf("gateway: route event history disabled (prune: %v)\n", err)
	}
	if err := srv.SetDebugStore(ctx, db); err != nil {
		fmt.Printf("gateway: debug capture disabled (prune: %v)\n", err)
	} else {
		srv.SetDebugObserver(debuglog.New(db))
	}
	return db
}

// attachSDLC wires the SDLC orchestrator with the built-in Qoder CN driver.
// Failure is non-fatal: the rest of the gateway keeps serving.
func attachSDLC(ctx context.Context, srv *gateway.Server, db *store.Store) *orchestrator.Engine {
	registry := driver.NewRegistry()
	if err := registry.Register(qodercn.New("")); err != nil {
		fmt.Printf("gateway: SDLC disabled (register driver: %v)\n", err)
		return nil
	}
	engine := orchestrator.New(db, registry)
	recovered, err := engine.Init(ctx)
	if err != nil {
		fmt.Printf("gateway: SDLC disabled (init: %v)\n", err)
		return nil
	}
	if recovered > 0 {
		fmt.Printf("gateway: SDLC recovered %d interrupted work item(s) (blocked, retryable)\n", recovered)
	}
	srv.SetSDLCEngine(engine)
	return engine
}

// attachOps starts the ops run engine inside the gateway process and recovers
// unfinished runs left by a previous process.
func attachOps(ctx context.Context, srv *gateway.Server, db *store.Store) *ops.Engine {
	st := ops.NewStore(db)
	ex := ops.NewExecutor(st, ops.ExecutorOptions{})
	engine := ops.NewEngine(st, ex, ops.EngineOptions{})
	recovered, err := engine.Init(ctx)
	if err != nil {
		fmt.Printf("gateway: ops disabled (init: %v)\n", err)
		return nil
	}
	if recovered > 0 {
		fmt.Printf("gateway: ops recovered %d interrupted run(s) (interrupted, resumable)\n", recovered)
	}
	srv.SetOps(gateway.NewLocalOpsService(st, engine))
	return engine
}

// attachAccess wires the access broker into the gateway and interrupts any
// sessions left active by a previous process.
func attachAccess(ctx context.Context, srv *gateway.Server, db *store.Store) *access.Service {
	st := access.NewStore(db)
	svc, err := access.NewService(st, access.ServiceOptions{
		DataDir: filepath.Join(service.HomeDir(), ".silphium", "access"),
	})
	if err != nil {
		fmt.Printf("gateway: access disabled (init: %v)\n", err)
		return nil
	}
	recovered, err := svc.Init(ctx)
	if err != nil {
		fmt.Printf("gateway: access disabled (recover: %v)\n", err)
		return nil
	}
	if recovered > 0 {
		fmt.Printf("gateway: access recovered %d interrupted session(s)\n", recovered)
	}
	srv.SetAccess(svc)
	return svc
}

// cmdbTargetSource projects access targets onto the credential-free cmdb
// view (no gateway key, accounts or secret refs, R11).
type cmdbTargetSource struct {
	svc *access.Service
}

func (a cmdbTargetSource) ListTargets(ctx context.Context) ([]cmdb.TargetInfo, error) {
	targets, err := a.svc.Targets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]cmdb.TargetInfo, 0, len(targets))
	for _, t := range targets {
		out = append(out, cmdb.TargetInfo{
			Key: t.Key, Kind: t.Kind, Name: t.Name, Project: t.Project, Env: t.Env,
			Address: t.Address, Port: t.Port, Engine: t.Engine, Database: t.Database,
			KubeContext: t.KubeContext, Enabled: t.Enabled, Labels: t.Labels,
		})
	}
	return out, nil
}

// cmdbDocLookup resolves "doc:<id>" links to kb titles. A missing or
// soft-deleted doc simply stays absent from the map; Context marks it Missing.
type cmdbDocLookup struct {
	db *store.Store
}

func (l cmdbDocLookup) DocTitles(ctx context.Context, ids []string) (map[string]cmdb.DocInfo, error) {
	out := make(map[string]cmdb.DocInfo, len(ids))
	for _, id := range ids {
		doc, err := l.db.GetKBDoc(ctx, id)
		if err != nil {
			if errors.Is(err, store.ErrKBDocNotFound) {
				continue
			}
			return out, err
		}
		out[id] = cmdb.DocInfo{Title: doc.Title, Scope: doc.Scope}
	}
	return out, nil
}

// attachEvents wires the 事件收件箱（events）: dws listeners for DingTalk IM (all
// direct + all group + @me), OA approvals and new mail. It never fails
// startup — a missing or logged-out dws shows up as a source state on the page.
// Listeners start in srv.Start (events.Run) and stop with the gateway context.
func attachEvents(srv *gateway.Server, db *store.Store, cfg *service.Config, triageSvc *triage.Service) *events.Service {
	opts := events.Options{
		Store:        events.NewStore(db),
		Bin:          integrations.ResolveDWS(cfg.Events.DwsBin),
		MailEmailUID: cfg.Events.MailEmailUID,
		SelfOpenID:   cfg.Events.SelfOpenDingTalkID,
	}
	if triageSvc != nil {
		// 入账回调只做非阻塞入队；是否在研判范围内由 triage 自己按事件类型判断。
		opts.OnEvent = func(ev events.Event) { triageSvc.OnEvent(ev.ID, ev.Kind) }
	}
	svc := events.NewService(opts)
	srv.SetEvents(svc)
	return svc
}

// attachTriage wires 事件研判（triage）: a background worker pool inside the
// gateway that triages in-scope events after they land, and serves
// /api/triage/*. Returns nil when [triage].enabled = false.
func attachTriage(srv *gateway.Server, db *store.Store, cfg *service.Config, mem *memory.Memory, kbSvc *kb.Service, cmdbSvc *cmdb.Service) *triage.Service {
	if !cfg.Triage.Enabled {
		return nil
	}
	client, model := srv.BuildFeatureCompleter(gateway.FeatureTriage, cfg.Triage.Model, 60*time.Second)
	if client == nil {
		fmt.Printf("gateway: triage 已启用但没有可用的对话模型，研判会记录为失败（在 gateway 配置默认对话模型或 [triage].model）\n")
	}
	opts := triage.Options{
		Store:   triage.NewStore(db),
		Client:  client,
		Model:   model,
		Sender:  &triage.DwsSender{Bin: integrations.ResolveDWS(cfg.Events.DwsBin)},
		Enabled: true,
	}
	if mem != nil {
		opts.Sources.Memory = mem
	}
	if cmdbSvc != nil {
		opts.Sources.CMDB = cmdbSvc
	}
	if kbSvc != nil {
		opts.Sources.KB = kbSvc
	}
	svc := triage.NewService(opts)
	srv.SetTriage(svc)
	return svc
}

// attachIntegrations wires 平台集成（integrations）: the DingTalk integration page
// probes dws, installs it via npm and runs `dws auth login` from the Web UI.
// After dws becomes available or the user logs in, the events listeners are
// pointed at the resolved dws path and reconnected right away; after the user
// logs out, the listeners stop until the next successful login.
func attachIntegrations(srv *gateway.Server, cfg *service.Config, ev *events.Service) *integrations.Service {
	opts := integrations.Options{DWSBin: cfg.Events.DwsBin}
	if ev != nil {
		opts.OnDWSReady = func(path string) {
			ev.SetBin(path)
			ev.Reconnect()
		}
		opts.OnAuthorized = func() {
			ev.ResumeAfterLogin()
		}
		opts.OnLoggedOut = func() {
			ev.HaltForLogout()
		}
		// dws's read-only status can still say logged in after the login has
		// gone stale; the listeners are the ones that find out, so let the
		// integrations page surface that as "重新登录".
		opts.AuthStale = ev.AuthStale
	}
	svc := integrations.NewService(opts)
	srv.SetIntegrations(svc)
	return svc
}

// attachCMDB wires the configuration-item ledger. It never fails startup: the
// schema is applied by the regular migration pass and cmdb_* tables are
// additive.
func attachCMDB(srv *gateway.Server, db *store.Store, accessSvc *access.Service) *cmdb.Service {
	opts := cmdb.Options{Docs: cmdbDocLookup{db: db}}
	if accessSvc != nil {
		opts.Targets = cmdbTargetSource{svc: accessSvc}
	}
	// cmdb_secret is sealed under a subkey of the same access master key that
	// protects access recordings / encrypted-file secrets. A missing or broken
	// key only disables secret writes (503 secret_unavailable); the rest of
	// CMDB keeps working.
	if key, err := access.LoadMasterKey(filepath.Join(service.HomeDir(), ".silphium", "access")); err != nil {
		fmt.Printf("gateway: cmdb secrets disabled (master key: %v)\n", err)
	} else {
		opts.SecretKey = key
	}
	svc := cmdb.NewService(cmdb.NewStore(db), opts)
	srv.SetCMDB(svc)
	return svc
}

// applyGatewayStartFlags parses the start/restart overrides. Flags apply to this
// launch only; to persist a listener change, edit ~/.silphium/config.toml or run
// `silphium setup --gateway-host 0.0.0.0`.
func applyGatewayStartFlags(cmd string, cfg *service.Config, args []string) error {
	fs := flag.NewFlagSet("gateway "+cmd, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	host := fs.String("host", cfg.Gateway.Host, "监听地址（远程访问可设为 0.0.0.0）")
	port := fs.Int("port", cfg.Gateway.Port, "监听端口")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
	}
	if *port <= 0 || *port > 65535 {
		return fmt.Errorf("--port 必须在 1–65535 之间，收到 %d", *port)
	}
	cfg.Gateway.Host = strings.TrimSpace(*host)
	cfg.Gateway.Port = *port
	return nil
}

// runGatewayTokens lists, renames, binds or revokes tokens issued by
// device_code logins. A token's name is its usage caller in the attribution
// report; its bound default provider decides where virtual-model requests go.
func runGatewayTokens(args []string) error {
	const usage = "usage: silphium gateway tokens <list|revoke <id>|rename <id> <name>|bind <id> <provider|-> >"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	path := service.GatewayTokensPath()
	switch args[0] {
	case "list", "ls":
		records, err := gateway.ListTokens(path)
		if err != nil {
			return fmt.Errorf("读取 token 列表失败: %w", err)
		}
		if len(records) == 0 {
			fmt.Println("没有已签发的 device token")
			return nil
		}
		fmt.Printf("%-10s %-24s %-20s %s\n", "ID", "CREATED", "DEFAULT PROVIDER", "NAME")
		for _, rec := range records {
			provider := rec.DefaultProvider
			if provider == "" {
				provider = "-"
			}
			fmt.Printf("%-10s %-24s %-20s %s\n", rec.ID, rec.CreatedAt.Local().Format("2006-01-02 15:04:05"), provider, rec.Name)
		}
		return nil
	case "revoke", "rm":
		if len(args) < 2 {
			return fmt.Errorf("usage: silphium gateway tokens revoke <id>")
		}
		removed, err := gateway.RevokeToken(path, args[1])
		if err != nil {
			return fmt.Errorf("吊销 token 失败: %w", err)
		}
		if !removed {
			return fmt.Errorf("未找到 token: %s", args[1])
		}
		fmt.Printf("✓ 已吊销 token %s\n", args[1])
		return nil
	case "rename":
		if len(args) < 3 {
			return fmt.Errorf("usage: silphium gateway tokens rename <id> <name>")
		}
		name := strings.Join(args[2:], " ")
		rec, err := gateway.RenameToken(path, args[1], name)
		if err != nil {
			return fmt.Errorf("改名 token 失败: %w", err)
		}
		fmt.Printf("✓ token %s 改名为「%s」\n", rec.ID, rec.Name)
		return nil
	case "bind":
		if len(args) < 3 {
			return fmt.Errorf("usage: silphium gateway tokens bind <id> <provider|->")
		}
		provider := strings.TrimSpace(args[2])
		if provider == "-" || provider == "none" {
			provider = ""
		} else {
			cfg, err := service.LoadConfig(service.ConfigPath())
			if err != nil {
				return fmt.Errorf("读取配置失败: %w", err)
			}
			names := make([]string, 0, len(cfg.Gateway.Providers))
			found := false
			for _, p := range cfg.Gateway.Providers {
				names = append(names, p.Name)
				if p.Name == provider {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("厂商 %q 不在配置里（可用：%s）", provider, strings.Join(names, "、"))
			}
		}
		rec, err := gateway.BindTokenProvider(path, args[1], provider)
		if err != nil {
			return fmt.Errorf("绑定 token 失败: %w", err)
		}
		if rec.DefaultProvider == "" {
			fmt.Printf("✓ token %s 已解除默认厂商绑定（虚拟模型走网关默认模型）\n", rec.ID)
		} else {
			fmt.Printf("✓ token %s 默认厂商绑定为 %s\n", rec.ID, rec.DefaultProvider)
		}
		return nil
	default:
		return fmt.Errorf("unknown tokens command: %s (%s)", args[0], usage)
	}
}

// reloadGatewayFromFile re-reads the config file and applies the hot-reloadable
// gateway settings. Listener changes (host/port) require a restart and are
// reported by Server.Reload.
func reloadGatewayFromFile(srv *gateway.Server) {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		fmt.Printf("SIGHUP reload failed: load config: %v\n", err)
		return
	}
	gw := cfg.Gateway
	if err := srv.Reload(&gw); err != nil {
		fmt.Printf("SIGHUP reload: %v\n", err)
		return
	}
	fmt.Printf("Gateway config reloaded: providers=%s default_model=%s compress=%v (min=%d keep=%d)\n",
		strings.Join(gw.ProviderNames(), ","), gw.DefaultModel, gw.Compress, gw.CompressMin, gw.CompressKeep)
}
