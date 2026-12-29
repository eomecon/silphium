package access

import (
	"fmt"
	"regexp"
	"strings"
)

type PolicyInput struct {
	Target  Target
	Account Account
	Grants  []Grant
	Trace   TraceContext
	Request ExecRequest
}

func effectRank(effect string) int {
	switch effect {
	case EffectRead:
		return 1
	case EffectWrite:
		return 2
	case EffectDestructive:
		return 3
	default:
		return 0
	}
}

func validEffect(effect string) bool {
	return effectRank(effect) > 0
}

// Check evaluates the requested operation against matching grants. Anything
// not explicitly allowed is denied; invalid deny expressions fail closed.
func Check(in PolicyInput) Decision {
	req := in.Request
	mode := requestMode(req)
	hasSFTPFields := req.SFTPOp != "" || req.RemotePath != "" || req.RemotePathTo != "" || len(req.Content) > 0
	if mode == ModeK8s && (req.Query != "" || req.SFTP || req.Shell || req.Interactive ||
		len(req.Argv) > 0 || len(req.Input) > 0 || hasSFTPFields) ||
		mode == ModeQuery && (req.SFTP || req.Shell || req.Interactive || len(req.Argv) > 0 ||
			len(req.Input) > 0 || hasSFTPFields) ||
		mode == ModeSFTP && (req.Shell || req.Interactive || req.Query != "" ||
			len(req.Argv) > 0 || len(req.Input) > 0) ||
		mode == ModeShell && (req.Query != "" || req.SFTP || len(req.Argv) > 0 || hasSFTPFields) ||
		mode == ModeExec && (req.Query != "" || req.SFTP || req.Shell || hasSFTPFields) {
		return Decision{Effect: normalizedEffect(req.Effect), Reason: "操作模式冲突"}
	}
	var kubeOp *KubeOperation
	if mode == ModeK8s {
		op, opErr := normalizeKubeOperation(req.K8s, in.Target)
		if opErr != nil {
			return Decision{Effect: normalizedEffect(req.Effect), Reason: opErr.Error()}
		}
		kubeOp = &op
	}
	effect := strings.ToLower(strings.TrimSpace(req.Effect))
	if effect == "" {
		if mode == ModeQuery {
			if analysis, err := analyzeSQL(in.Target.Engine, req.Query); err == nil {
				effect = analysis.Effect
			} else {
				effect = EffectRead
			}
		} else if mode == ModeK8s && kubeOp != nil {
			effect = kubeVerbEffect(kubeOp.Verb)
		} else {
			effect = normalizedRequestEffect(req)
		}
	}
	if !validEffect(effect) {
		return Decision{Effect: effect, Reason: "无效的 effect"}
	}
	var requiredEffect string
	if mode == ModeK8s && kubeOp != nil {
		requiredEffect = kubeVerbEffect(kubeOp.Verb)
	} else {
		var ok bool
		requiredEffect, ok = modeMinimumEffectFor(in.Target.Engine, req)
		if !ok {
			if mode == ModeQuery {
				return Decision{Effect: effect, Reason: "SQL 无法识别或包含多条语句"}
			}
			return Decision{Effect: effect, Reason: "不支持的 sftp 操作"}
		}
	}
	if effectRank(effect) < effectRank(requiredEffect) {
		return Decision{Effect: effect, Reason: "effect 不足：当前操作至少需要 " + requiredEffect}
	}
	if in.Target.Key == "" || in.Account.Key == "" {
		return Decision{Effect: effect, Reason: "缺少目标或账号"}
	}
	if !in.Target.Enabled {
		return Decision{Effect: effect, Reason: "目标已禁用"}
	}
	if !in.Account.Enabled {
		return Decision{Effect: effect, Reason: "账号已禁用"}
	}
	if in.Account.TargetKey != in.Target.Key {
		return Decision{Effect: effect, Reason: "账号不属于该目标"}
	}

	base := matchingGrants(in)
	switch in.Target.Kind {
	case TargetKindSSH:
		if mode == ModeQuery {
			return Decision{Effect: effect, Reason: "SSH 目标不支持 SQL 查询"}
		}
		if mode == ModeK8s {
			return Decision{Effect: effect, Reason: "SSH 目标不支持 Kubernetes 操作"}
		}
		if in.Account.AuthType != AuthPassword && in.Account.AuthType != AuthSSHKey {
			return Decision{Effect: effect, Reason: "当前仅支持 password/ssh_key 账号"}
		}
		if mode == ModeExec && len(req.Argv) == 0 {
			return Decision{Effect: effect, Reason: "argv 不能为空"}
		}
		if len(base) == 0 {
			return Decision{Effect: effect, Reason: "没有匹配的授权"}
		}
		return checkSSHPolicy(in, effect, mode, base)
	case TargetKindDB:
		if mode != ModeQuery {
			return Decision{Effect: effect, Reason: "DB 目标仅支持 query 模式"}
		}
		if in.Account.AuthType != AuthDBPassword && in.Account.AuthType != AuthDBToken {
			return Decision{Effect: effect, Reason: "DB 目标仅支持 db_password/db_token 账号"}
		}
		analysis, err := analyzeSQL(in.Target.Engine, req.Query)
		if err != nil {
			return Decision{Effect: effect, Reason: "SQL 无法识别或包含多条语句"}
		}
		if len(base) == 0 {
			return Decision{Effect: effect, Reason: "没有匹配的授权"}
		}
		return checkDBPolicy(effect, analysis.Normalized, base)
	case TargetKindK8s:
		if mode != ModeK8s || kubeOp == nil {
			return Decision{Effect: effect, Reason: "K8s 目标仅支持 k8s 操作"}
		}
		if in.Account.AuthType != AuthKubeconfig {
			return Decision{Effect: effect, Reason: "K8s 目标仅支持 kubeconfig 账号"}
		}
		if effectRank(effect) < effectRank(kubeVerbEffect(kubeOp.Verb)) {
			return Decision{Effect: effect, Reason: "effect 不足：当前操作至少需要 " + kubeVerbEffect(kubeOp.Verb)}
		}
		if len(base) == 0 {
			return Decision{Effect: effect, Reason: "没有匹配的授权"}
		}
		return checkKubePolicy(effect, *kubeOp, base)
	default:
		return Decision{Effect: effect, Reason: "当前仅支持 SSH/DB/K8s 目标"}
	}
}

func matchingGrants(in PolicyInput) []Grant {
	base := make([]Grant, 0, len(in.Grants))
	for _, g := range in.Grants {
		if !g.Enabled || g.TargetKey != in.Target.Key {
			continue
		}
		if g.AccountKey != "" && g.AccountKey != in.Account.Key {
			continue
		}
		if g.ProfileKey != "" && g.ProfileKey != in.Trace.ProfileKey {
			continue
		}
		base = append(base, g)
	}
	return base
}

func checkSSHPolicy(in PolicyInput, effect, mode string, base []Grant) Decision {
	req := in.Request
	var best *Grant
	bestRank := 0
	bestPrefix := -1
	sawLowerEffect := false
	sawMissingShell := false
	sawMissingPTY := false
	sawMissingSFTP := false
	for i := range base {
		g := &base[i]
		if mode == ModeSFTP && !g.AllowSFTP {
			sawMissingSFTP = true
			continue
		}
		if mode == ModeShell && !g.AllowShell {
			sawMissingShell = true
			continue
		}
		if (mode == ModeShell || req.Interactive) && !g.AllowPTY {
			sawMissingPTY = true
			continue
		}
		rank := effectRank(g.Effect)
		if rank < effectRank(effect) {
			sawLowerEffect = true
			continue
		}
		prefixLen := 0
		if mode == ModeShell {
			if reason := deniedByPattern(g.ArgvDeny, []string{string(req.Input)}); reason != "" {
				return Decision{Effect: effect, Reason: reason, GrantKey: g.Key}
			}
		}
		if mode == ModeExec {
			if len(g.ArgvAllow) == 0 {
				continue
			}
			if reason := deniedByPattern(g.ArgvDeny, req.Argv); reason != "" {
				return Decision{Effect: effect, Reason: reason, GrantKey: g.Key}
			}
			var allowed bool
			prefixLen, allowed = argvAllowed(g.ArgvAllow, req.Argv)
			if !allowed {
				continue
			}
		}
		if best == nil || rank < bestRank || (rank == bestRank && prefixLen > bestPrefix) ||
			(rank == bestRank && prefixLen == bestPrefix && g.Key < best.Key) {
			best = g
			bestRank = rank
			bestPrefix = prefixLen
		}
	}
	if best == nil {
		if sawLowerEffect {
			return Decision{Effect: effect, Reason: "授权 effect 不足"}
		}
		if sawMissingShell || sawMissingPTY || sawMissingSFTP {
			switch {
			case sawMissingShell && sawMissingPTY:
				return Decision{Effect: effect, Reason: "授权未开启 allow_shell/allow_pty"}
			case sawMissingShell:
				return Decision{Effect: effect, Reason: "授权未开启 allow_shell"}
			case sawMissingSFTP:
				return Decision{Effect: effect, Reason: "授权未开启 allow_sftp"}
			default:
				return Decision{Effect: effect, Reason: "授权未开启 allow_pty"}
			}
		}
		if mode == ModeExec {
			return Decision{Effect: effect, Reason: "命令不在 argv_allow 范围内"}
		}
		return Decision{Effect: effect, Reason: "没有匹配的授权"}
	}

	decision := Decision{
		Allow:            true,
		Effect:           effect,
		RequiresApproval: effect == EffectDestructive || best.RequireApproval,
		GrantKey:         best.Key,
		MatchedRule:      "grant:" + best.Key,
		Constraints:      grantConstraints(best),
	}
	if decision.RequiresApproval {
		decision.Reason = "requires approval"
	}
	return decision
}

func checkDBPolicy(effect, normalized string, base []Grant) Decision {
	var best *Grant
	bestRank := 0
	bestRule := ""
	sawLowerEffect := false
	sawNotAllowed := false
	for i := range base {
		g := &base[i]
		if len(g.QueryAllow) == 0 {
			continue
		}
		if reason := deniedBySQLPatterns(g.QueryDeny, normalized); reason != "" {
			return Decision{Effect: effect, Reason: reason, GrantKey: g.Key}
		}
		allowed, rule, errReason := sqlAllowed(g.QueryAllow, normalized)
		if errReason != "" {
			return Decision{Effect: effect, Reason: errReason, GrantKey: g.Key}
		}
		if !allowed {
			sawNotAllowed = true
			continue
		}
		rank := effectRank(g.Effect)
		if rank < effectRank(effect) {
			sawLowerEffect = true
			continue
		}
		if best == nil || rank < bestRank || (rank == bestRank && g.Key < best.Key) {
			best = g
			bestRank = rank
			bestRule = rule
		}
	}
	if best == nil {
		if sawLowerEffect {
			return Decision{Effect: effect, Reason: "授权 effect 不足"}
		}
		if sawNotAllowed {
			return Decision{Effect: effect, Reason: "SQL 不在 query_allow 范围内"}
		}
		return Decision{Effect: effect, Reason: "没有匹配的授权"}
	}
	decision := Decision{
		Allow:            true,
		Effect:           effect,
		RequiresApproval: effect == EffectDestructive || best.RequireApproval,
		GrantKey:         best.Key,
		MatchedRule:      "grant:" + best.Key + ":" + bestRule,
		Constraints:      grantConstraints(best),
	}
	if decision.RequiresApproval {
		decision.Reason = "requires approval"
	}
	return decision
}

func deniedBySQLPatterns(patterns []string, normalized string) string {
	for _, pattern := range patterns {
		re, err := compileSQLPolicyPattern(pattern)
		if err != nil {
			return fmt.Sprintf("query_deny 正则无效: %v", err)
		}
		if re.MatchString(normalized) {
			return "SQL 命中 query_deny"
		}
	}
	return ""
}

func sqlAllowed(patterns []string, normalized string) (bool, string, string) {
	for i, pattern := range patterns {
		re, err := compileSQLPolicyPattern(pattern)
		if err != nil {
			return false, "", fmt.Sprintf("query_allow 正则无效: %v", err)
		}
		if re.MatchString(normalized) {
			return true, fmt.Sprintf("allow[%d]", i), ""
		}
	}
	return false, "", ""
}

func normalizedEffect(effect string) string {
	effect = strings.ToLower(strings.TrimSpace(effect))
	if effect == "" {
		return EffectRead
	}
	return effect
}

func requestMode(req ExecRequest) string {
	if req.K8s != nil {
		return ModeK8s
	}
	if req.Query != "" {
		return ModeQuery
	}
	if req.SFTP {
		return ModeSFTP
	}
	if req.Shell {
		return ModeShell
	}
	return ModeExec
}

func requestEffect(req ExecRequest) string {
	effect := strings.ToLower(strings.TrimSpace(req.Effect))
	if effect != "" {
		return effect
	}
	if req.SFTP {
		if required, ok := sftpOperationEffect(req.SFTPOp); ok {
			return required
		}
	}
	if req.Shell {
		return EffectWrite
	}
	return EffectRead
}

func normalizedRequestEffect(req ExecRequest) string {
	return normalizedEffect(requestEffect(req))
}

func modeMinimumEffectFor(engine string, req ExecRequest) (string, bool) {
	if requestMode(req) == ModeQuery {
		analysis, err := analyzeSQL(engine, req.Query)
		if err != nil {
			return "", false
		}
		return analysis.Effect, true
	}
	return modeMinimumEffect(req)
}

func modeMinimumEffect(req ExecRequest) (string, bool) {
	switch requestMode(req) {
	case ModeSFTP:
		return sftpOperationEffect(req.SFTPOp)
	case ModeShell:
		return EffectWrite, true
	default:
		return EffectRead, true
	}
}

func sftpOperationEffect(op string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "list", "stat", "download":
		return EffectRead, true
	case "upload", "mkdir", "rename":
		return EffectWrite, true
	case "remove":
		return EffectDestructive, true
	default:
		return "", false
	}
}

func deniedByPattern(patterns []string, argv []string) string {
	if len(patterns) == 0 {
		return ""
	}
	joined := strings.Join(argv, " ")
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Sprintf("argv_deny 正则无效: %v", err)
		}
		if re.MatchString(joined) {
			return "命令命中 argv_deny"
		}
		for _, arg := range argv {
			if re.MatchString(arg) {
				return "命令命中 argv_deny"
			}
		}
	}
	return ""
}

func argvAllowed(prefixes [][]string, argv []string) (int, bool) {
	if len(prefixes) == 0 {
		return 0, false
	}
	best := -1
	for _, prefix := range prefixes {
		if len(prefix) == 0 || len(prefix) > len(argv) {
			continue
		}
		match := true
		for i := range prefix {
			if prefix[i] != argv[i] {
				match = false
				break
			}
		}
		if match && len(prefix) > best {
			best = len(prefix)
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

func grantConstraints(g *Grant) []string {
	if g == nil {
		return nil
	}
	out := []string{"effect<=" + g.Effect}
	if len(g.ArgvAllow) > 0 {
		out = append(out, "argv_allow")
	}
	if len(g.ArgvDeny) > 0 {
		out = append(out, "argv_deny")
	}
	if len(g.QueryAllow) > 0 {
		out = append(out, "query_allow")
	}
	if len(g.QueryDeny) > 0 {
		out = append(out, "query_deny")
	}
	if len(g.KubeVerbs) > 0 {
		out = append(out, "kube_verbs")
	}
	if len(g.KubeResources) > 0 {
		out = append(out, "kube_resources")
	}
	if len(g.KubeNamespaces) > 0 {
		out = append(out, "kube_namespaces")
	}
	if len(g.KubeDeny) > 0 {
		out = append(out, "kube_deny")
	}
	if g.RequireApproval {
		out = append(out, "require_approval")
	}
	if g.AllowPTY {
		out = append(out, "pty")
	}
	if g.AllowShell {
		out = append(out, "shell")
	}
	if g.AllowSFTP {
		out = append(out, "sftp")
	}
	return out
}
