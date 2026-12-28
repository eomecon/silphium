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
	"text/tabwriter"

	"github.com/eomecon/silphium/internal/bot"
	"github.com/eomecon/silphium/internal/ops"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/skill"
	"github.com/eomecon/silphium/internal/store"
)

const skillUsage = `skill 参数:
  list                                       列出本地技能库
  show <key>                                 查看技能详情与 SKILL.md
  install <source> [--path <subdir>] [--key <key>] [--name <name>] [--description <desc>] [--force]
                                             安装本地目录或 Git 仓库中的技能
  remove <key> [--force]                     移除技能；仍被 Bot 绑定时需 --force
  bind <bot-key> <skill-key>...              为 Bot 绑定技能
  unbind <bot-key> <skill-key>...            解除 Bot 的技能绑定`

func runSkill(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, skillUsage)
		return errors.New("缺少 skill 子命令")
	}
	switch args[0] {
	case "list", "ls":
		return runSkillList(args[1:])
	case "show":
		return runSkillShow(args[1:])
	case "install", "add":
		return runSkillInstall(args[1:])
	case "remove", "rm", "uninstall":
		return runSkillRemove(args[1:])
	case "bind":
		return runSkillBind(args[1:], true)
	case "unbind":
		return runSkillBind(args[1:], false)
	case "help", "-h", "--help":
		fmt.Println(skillUsage)
		return nil
	default:
		fmt.Fprintln(os.Stderr, skillUsage)
		return fmt.Errorf("未知 skill 子命令 %q", args[0])
	}
}

func runSkillList(args []string) error {
	fs := newFlagSet("skill list")
	db := registerDBFlags(fs)
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: silphium skill list")
	}
	ctx, s, closeStore, err := openSkillCommand(db)
	if err != nil {
		return err
	}
	defer closeStore()
	rows, err := s.SDLCSkills(ctx)
	if err != nil {
		return fmt.Errorf("查询技能失败: %w", err)
	}
	if len(rows) == 0 {
		fmt.Println("尚未安装任何技能")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "KEY\tNAME\tDESCRIPTION\tPATH")
	for _, sk := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", sk.Key, oneLine(sk.Name), oneLine(sk.Description), sk.Path)
	}
	return tw.Flush()
}

func runSkillShow(args []string) error {
	fs := newFlagSet("skill show")
	db := registerDBFlags(fs)
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: silphium skill show <key>")
	}
	key := strings.TrimSpace(fs.Arg(0))
	ctx, s, closeStore, err := openSkillCommand(db)
	if err != nil {
		return err
	}
	defer closeStore()
	sk, err := s.SDLCSkill(ctx, key)
	if err != nil {
		if errors.Is(err, store.ErrSDLCNotFound) {
			return fmt.Errorf("技能 %q 不存在", key)
		}
		return fmt.Errorf("查询技能失败: %w", err)
	}
	fmt.Printf("key: %s\nname: %s\n", sk.Key, sk.Name)
	if sk.Description != "" {
		fmt.Printf("description: %s\n", sk.Description)
	}
	fmt.Printf("path: %s\nsource: %s\n", sk.Path, sk.Source)
	if sk.SourcePath != "" {
		fmt.Printf("source_path: %s\n", sk.SourcePath)
	}
	bots, err := s.SDLCBots(ctx)
	if err != nil {
		return fmt.Errorf("查询 Bot 失败: %w", err)
	}
	var bound []string
	for _, b := range bots {
		if containsString(b.SkillKeys, key) {
			bound = append(bound, b.Key)
		}
	}
	if len(bound) > 0 {
		fmt.Printf("bound_bots: %s\n", strings.Join(bound, ", "))
	}
	doc, err := skill.ReadSkillDocument(sk.Path)
	if err != nil {
		return fmt.Errorf("读取技能文件失败: %w", err)
	}
	fmt.Printf("\n%s", doc)
	if !strings.HasSuffix(doc, "\n") {
		fmt.Println()
	}
	return nil
}

func runSkillInstall(args []string) error {
	fs := newFlagSet("skill install")
	db := registerDBFlags(fs)
	pathFlag := fs.String("path", "", "技能在源中的相对目录")
	keyFlag := fs.String("key", "", "技能 key（默认从 name 推导）")
	nameFlag := fs.String("name", "", "覆盖 SKILL.md 中的名称")
	descFlag := fs.String("description", "", "覆盖 SKILL.md 中的描述")
	force := fs.Bool("force", false, "覆盖已安装的同 key 技能")
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: silphium skill install <source> [--path <subdir>] [--key <key>] [--name <name>] [--description <desc>] [--force]")
	}
	source := strings.TrimSpace(fs.Arg(0))
	if source == "" {
		return fmt.Errorf("技能源不能为空")
	}
	root, cleanup, err := skill.PrepareSource(source)
	if err != nil {
		return err
	}
	defer cleanup()
	candidate, err := skill.Select(root, strings.TrimSpace(*pathFlag))
	if err != nil {
		return err
	}
	meta := candidate.Metadata
	if v := strings.TrimSpace(*nameFlag); v != "" {
		meta.Name = v
	}
	if v := strings.TrimSpace(*descFlag); v != "" {
		meta.Description = v
	}
	key := strings.TrimSpace(*keyFlag)
	if key == "" {
		key, err = skill.KeyFor(meta, candidate.Dir)
		if err != nil {
			return err
		}
	}
	if !skill.ValidateKey(key) {
		return fmt.Errorf("无效技能 key %q（仅允许小写字母、数字、-、_，且以字母或数字开头）", key)
	}
	libraryDir, err := skill.DefaultLibraryDir()
	if err != nil {
		return err
	}
	destPath := filepath.Join(libraryDir, key)
	pkg, hasOps, err := ops.LoadPackage(candidate.Dir, key, destPath)
	if err != nil {
		return fmt.Errorf("能力包声明无效: %w", err)
	}

	ctx, s, closeStore, err := openSkillCommand(db)
	if err != nil {
		return err
	}
	defer closeStore()
	existing, existingErr := s.SDLCSkill(ctx, key)
	hadExisting := existingErr == nil
	if existingErr != nil && !errors.Is(existingErr, store.ErrSDLCNotFound) {
		return fmt.Errorf("查询技能失败: %w", existingErr)
	}
	staged, err := skill.StageLibrary(libraryDir, key, candidate.Dir, *force)
	if err != nil {
		return err
	}
	installed, err := s.UpsertSkill(ctx, sdlc.Skill{
		Key: key, Name: meta.Name, Description: meta.Description,
		Path: staged.Dest, Source: source, SourcePath: candidate.Rel,
	})
	if err != nil {
		_ = staged.Rollback()
		return fmt.Errorf("保存技能失败: %w", err)
	}
	var registration ops.PackageRegistration
	if hasOps {
		registration, err = ops.NewStore(s).RegisterPackage(ctx, pkg, opsActorFromEnv())
		if err != nil {
			var restoreErr error
			if hadExisting {
				_, restoreErr = s.UpsertSkill(ctx, existing)
			} else {
				restoreErr = s.DeleteSkill(ctx, key)
			}
			rollbackErr := staged.Rollback()
			if restoreErr != nil || rollbackErr != nil {
				return fmt.Errorf("注册能力包失败: %w（回滚技能记录失败: %v，回滚技能目录失败: %v）", err, restoreErr, rollbackErr)
			}
			return fmt.Errorf("注册能力包失败: %w", err)
		}
	}
	staged.Commit()
	fmt.Printf("已安装技能 %s（%s）\n", installed.Key, installed.Name)
	fmt.Printf("path: %s\n", installed.Path)
	if hasOps {
		fmt.Printf("ops 能力包: %s（hash: %s）\n", registration.Package, registration.PackageHash)
		fmt.Printf("ops 注册: capability 新增 %d / 已存在 %d；adapter 新增 %d / 已存在 %d\n",
			registration.CapabilitiesCreated, registration.CapabilitiesExisting,
			registration.AdaptersCreated, registration.AdaptersExisting)
	}
	return nil
}

func opsActorFromEnv() ops.Actor {
	a := actorFromEnv()
	return ops.Actor{
		SessionID: a.SessionID, TurnID: a.TurnID, BotKey: a.BotKey,
		WorkItemID: a.WorkItemID, StageRunID: a.StageRunID, DispatchID: a.DispatchID,
	}
}

func runSkillRemove(args []string) error {
	fs := newFlagSet("skill remove")
	db := registerDBFlags(fs)
	force := fs.Bool("force", false, "解除全部 Bot 绑定并移除技能")
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: silphium skill remove <key> [--force]")
	}
	key := strings.TrimSpace(fs.Arg(0))
	ctx, s, closeStore, err := openSkillCommand(db)
	if err != nil {
		return err
	}
	defer closeStore()
	sk, err := s.SDLCSkill(ctx, key)
	if err != nil {
		if errors.Is(err, store.ErrSDLCNotFound) {
			return fmt.Errorf("技能 %q 不存在", key)
		}
		return fmt.Errorf("查询技能失败: %w", err)
	}
	bots, err := s.SDLCBots(ctx)
	if err != nil {
		return fmt.Errorf("查询 Bot 失败: %w", err)
	}
	var bound []string
	for _, b := range bots {
		if containsString(b.SkillKeys, key) {
			bound = append(bound, b.Key)
		}
	}
	if len(bound) > 0 && !*force {
		return fmt.Errorf("技能 %q 仍绑定到 Bot: %s；使用 --force 解除绑定并移除", key, strings.Join(bound, ", "))
	}
	if len(bound) > 0 {
		for _, b := range bots {
			if !containsString(b.SkillKeys, key) {
				continue
			}
			next := make([]string, 0, len(b.SkillKeys))
			for _, item := range b.SkillKeys {
				if item != key {
					next = append(next, item)
				}
			}
			b.SkillKeys = next
			if _, err := s.UpdateBot(ctx, b); err != nil {
				return fmt.Errorf("解除 Bot %q 绑定失败: %w", b.Key, err)
			}
		}
	}
	if err := s.DeleteSkill(ctx, key); err != nil {
		return fmt.Errorf("删除技能失败: %w", err)
	}
	libraryDir, err := skill.DefaultLibraryDir()
	if err != nil {
		return err
	}
	if err := skill.RemoveLibrary(libraryDir, key); err != nil {
		return fmt.Errorf("删除技能文件失败: %w", err)
	}
	fmt.Printf("已移除技能 %s", sk.Key)
	if len(bound) > 0 {
		fmt.Printf("（已解除 Bot 绑定: %s）", strings.Join(bound, ", "))
	}
	fmt.Println()
	return nil
}

func runSkillBind(args []string, bind bool) error {
	name := "unbind"
	if bind {
		name = "bind"
	}
	fs := newFlagSet("skill " + name)
	db := registerDBFlags(fs)
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return fmt.Errorf("usage: silphium skill %s <bot-key> <skill-key>", name)
	}
	botKey := strings.TrimSpace(fs.Arg(0))
	skillKeys := make([]string, 0, fs.NArg()-1)
	for _, raw := range fs.Args()[1:] {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		skillKeys = append(skillKeys, key)
	}
	if len(skillKeys) == 0 {
		return fmt.Errorf("至少指定一个 skill key")
	}
	ctx, s, closeStore, err := openSkillCommand(db)
	if err != nil {
		return err
	}
	defer closeStore()
	b, err := loadSkillBot(ctx, s, botKey)
	if err != nil {
		if errors.Is(err, store.ErrSDLCNotFound) {
			return fmt.Errorf("bot %q 不存在", botKey)
		}
		return fmt.Errorf("查询 Bot 失败: %w", err)
	}
	next := append([]string{}, b.SkillKeys...)
	if bind {
		for _, key := range skillKeys {
			if _, err := s.SDLCSkill(ctx, key); err != nil {
				if errors.Is(err, store.ErrSDLCNotFound) {
					return fmt.Errorf("技能 %q 不存在，请先执行 silphium skill install", key)
				}
				return fmt.Errorf("查询技能失败: %w", err)
			}
			if !containsString(next, key) {
				next = append(next, key)
			}
		}
	} else {
		remove := make(map[string]bool, len(skillKeys))
		for _, key := range skillKeys {
			remove[key] = true
		}
		filtered := make([]string, 0, len(next))
		for _, key := range next {
			if !remove[key] {
				filtered = append(filtered, key)
			}
		}
		if len(filtered) == len(next) {
			return fmt.Errorf("bot %q 未绑定指定技能", botKey)
		}
		next = filtered
	}
	b.SkillKeys = next
	updated, err := s.UpdateBot(ctx, b)
	if err != nil {
		return fmt.Errorf("更新 Bot 失败: %w", err)
	}
	if bind {
		fmt.Printf("已为 Bot %s 绑定技能: %s\n", updated.Key, strings.Join(updated.SkillKeys, ", "))
	} else if len(updated.SkillKeys) == 0 {
		fmt.Printf("已解除 Bot %s 的技能绑定，当前无绑定技能\n", updated.Key)
	} else {
		fmt.Printf("已解除 Bot %s 绑定，当前技能: %s\n", updated.Key, strings.Join(updated.SkillKeys, ", "))
	}
	return nil
}

func openSkillCommand(db *dbFlags) (context.Context, *store.Store, func(), error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	s, err := store.Open(ctx, db.config())
	if err != nil {
		stop()
		return nil, nil, nil, err
	}
	if _, err := s.ApplySchema(ctx); err != nil {
		_ = s.Close(ctx)
		stop()
		return nil, nil, nil, fmt.Errorf("apply schema: %w", err)
	}
	closeStore := func() {
		_ = s.Close(context.Background())
		stop()
	}
	return ctx, s, closeStore, nil
}

func loadSkillBot(ctx context.Context, s *store.Store, key string) (sdlc.Bot, error) {
	b, err := s.SDLCBot(ctx, key)
	if !errors.Is(err, store.ErrSDLCNotFound) {
		return b, err
	}
	if seedErr := s.EnsureSDLCSeeds(ctx, bot.BuiltinBots(), bot.BuiltinDriverProfile(), nil); seedErr != nil {
		return sdlc.Bot{}, seedErr
	}
	return s.SDLCBot(ctx, key)
}

func parseSkillArgs(fs *flag.FlagSet, args []string) error {
	reordered := make([]string, 0, len(args))
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		reordered = append(reordered, arg)
		name := strings.TrimLeft(arg, "-")
		if idx := strings.IndexByte(name, '='); idx >= 0 {
			continue
		}
		if name == "h" || name == "help" {
			continue
		}
		if f := fs.Lookup(name); f != nil {
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
		}
		if i+1 < len(args) && (!strings.HasPrefix(args[i+1], "-") || args[i+1] == "-") {
			i++
			reordered = append(reordered, args[i])
		}
	}
	reordered = append(reordered, positional...)
	return fs.Parse(reordered)
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
