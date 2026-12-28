package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

var (
	ErrSecretRefInvalid  = errors.New("ops secret_ref 无效")
	ErrSecretUnavailable = errors.New("ops secret 无法解析")
)

// SecretResolver resolves a secret reference at execution time. Resolved
// values must never be written to the ledger or evidence.
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// SecretRefError describes a bad or unavailable secret reference without ever
// including the resolved value.
type SecretRefError struct {
	Ref         string
	Reason      string
	Unavailable bool
}

func (e *SecretRefError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("secret_ref %q 无法解析", e.Ref)
	}
	return fmt.Sprintf("secret_ref %q %s", e.Ref, e.Reason)
}

func (e *SecretRefError) Unwrap() error {
	if e.Unavailable {
		return ErrSecretUnavailable
	}
	return ErrSecretRefInvalid
}

type parsedSecretRef struct {
	Scheme string
	Target string
}

// ParseSecretRef accepts env:NAME, env://NAME, config:KEY, config://KEY and
// bare local config keys.
func ParseSecretRef(ref string) (parsedSecretRef, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return parsedSecretRef{}, &SecretRefError{Ref: ref, Reason: "为空"}
	}
	var scheme, target string
	switch {
	case strings.HasPrefix(trimmed, "env://"):
		scheme, target = "env", strings.TrimPrefix(trimmed, "env://")
	case strings.HasPrefix(trimmed, "env:"):
		scheme, target = "env", strings.TrimPrefix(trimmed, "env:")
	case strings.HasPrefix(trimmed, "config://"):
		scheme, target = "config", strings.TrimPrefix(trimmed, "config://")
	case strings.HasPrefix(trimmed, "config:"):
		scheme, target = "config", strings.TrimPrefix(trimmed, "config:")
	case strings.HasPrefix(trimmed, "local://"):
		scheme, target = "config", strings.TrimPrefix(trimmed, "local://")
	case strings.HasPrefix(trimmed, "local:"):
		scheme, target = "config", strings.TrimPrefix(trimmed, "local:")
	case strings.Contains(trimmed, "://") || strings.Contains(trimmed, ":"):
		return parsedSecretRef{}, &SecretRefError{Ref: trimmed, Reason: "使用了不支持的引用协议"}
	default:
		scheme, target = "config", trimmed
	}
	target = strings.TrimSpace(target)
	if target == "" || strings.ContainsAny(target, "\x00\r\n") {
		return parsedSecretRef{}, &SecretRefError{Ref: trimmed, Reason: "缺少合法的目标名"}
	}
	return parsedSecretRef{Scheme: scheme, Target: target}, nil
}

// LocalSecretResolver reads secrets from the process environment for env: refs
// and from the provided local config map for config: refs.
type LocalSecretResolver struct {
	LookupEnv func(string) (string, bool)
	Config    map[string]string
}

func NewLocalSecretResolver(config map[string]string) *LocalSecretResolver {
	return &LocalSecretResolver{Config: config}
}

func (r *LocalSecretResolver) Resolve(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	parsed, err := ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	switch parsed.Scheme {
	case "env":
		lookup := r.LookupEnv
		if lookup == nil {
			lookup = os.LookupEnv
		}
		value, ok := lookup(parsed.Target)
		if !ok || value == "" {
			return "", &SecretRefError{Ref: strings.TrimSpace(ref), Reason: "对应的环境变量未设置", Unavailable: true}
		}
		return value, nil
	case "config":
		if r.Config == nil {
			return "", &SecretRefError{Ref: strings.TrimSpace(ref), Reason: "对应的本地配置键不存在", Unavailable: true}
		}
		value, ok := r.Config[parsed.Target]
		if !ok || value == "" {
			return "", &SecretRefError{Ref: strings.TrimSpace(ref), Reason: "对应的本地配置键不存在", Unavailable: true}
		}
		return value, nil
	default:
		return "", &SecretRefError{Ref: strings.TrimSpace(ref), Reason: "使用了不支持的引用协议"}
	}
}

func normalizeSecretKey(name string) string {
	replacer := strings.NewReplacer("-", "_", ".", "_", "/", "_", ":", "_")
	return strings.ToUpper(replacer.Replace(strings.TrimSpace(name)))
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func lookupProfileSecretRef(refs map[string]string, envName string) (string, string, bool) {
	if len(refs) == 0 {
		return "", "", false
	}
	if ref, ok := refs[envName]; ok && strings.TrimSpace(ref) != "" {
		return envName, ref, true
	}
	normalized := normalizeSecretKey(envName)
	for _, key := range sortedKeys(refs) {
		if normalizeSecretKey(key) == normalized && strings.TrimSpace(refs[key]) != "" {
			return key, refs[key], true
		}
	}
	for _, key := range sortedKeys(refs) {
		ref := refs[key]
		parsed, err := ParseSecretRef(ref)
		if err == nil && normalizeSecretKey(parsed.Target) == normalized {
			return key, ref, true
		}
	}
	return "", "", false
}

func lookupProfileVar(vars map[string]any, envName string) (any, bool) {
	if len(vars) == 0 {
		return nil, false
	}
	if value, ok := vars[envName]; ok {
		return value, true
	}
	normalized := normalizeSecretKey(envName)
	for _, key := range sortedKeys(vars) {
		if normalizeSecretKey(key) == normalized {
			return vars[key], true
		}
	}
	return nil, false
}

func scalarEnvString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case int:
		return strconv.Itoa(v), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", false
		}
		return strconv.FormatFloat(f, 'f', -1, 32), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", false
		}
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case json.Number:
		return v.String(), true
	default:
		return "", false
	}
}

func resolveCLIEnv(ctx context.Context, resolver SecretResolver, profile Profile, adapter Adapter) (map[string]string, []string, error) {
	if resolver == nil {
		resolver = NewLocalSecretResolver(nil)
	}
	env := make(map[string]string)
	seenNames := make(map[string]bool)
	var secrets []string
	for _, rawName := range adapter.EnvAllowlist {
		name := strings.TrimSpace(rawName)
		if name == "" || strings.ContainsAny(name, "=\x00\r\n") {
			return nil, nil, &ExecutionError{Kind: ErrorKindInvalidAdapter, Message: fmt.Sprintf("adapter %s 的 env_allowlist 包含非法变量名 %q", adapter.Key, rawName)}
		}
		if seenNames[name] {
			continue
		}
		seenNames[name] = true
		if _, ref, ok := lookupProfileSecretRef(profile.SecretRefs, name); ok {
			value, err := resolver.Resolve(ctx, ref)
			if err != nil {
				return nil, nil, &ExecutionError{
					Kind:    ErrorKindSecretResolution,
					Message: fmt.Sprintf("解析环境变量 %s 的密钥引用失败: %v", name, err),
				}
			}
			env[name] = value
			secrets = append(secrets, value)
			continue
		}
		if value, ok := lookupProfileVar(profile.Vars, name); ok {
			if text, ok := scalarEnvString(value); ok {
				env[name] = text
			}
		}
	}
	return env, uniqueStrings(secrets), nil
}

func resolveHeaderSecret(ctx context.Context, resolver SecretResolver, profile Profile, header, ref string) (string, error) {
	if resolver == nil {
		resolver = NewLocalSecretResolver(nil)
	}
	actual := strings.TrimSpace(ref)
	if profileRef, ok := profile.SecretRefs[ref]; ok && strings.TrimSpace(profileRef) != "" {
		actual = profileRef
	} else {
		for _, key := range sortedKeys(profile.SecretRefs) {
			if key == ref {
				continue
			}
			if normalizeSecretKey(key) == normalizeSecretKey(ref) {
				if strings.TrimSpace(profile.SecretRefs[key]) != "" {
					actual = profile.SecretRefs[key]
					break
				}
			}
		}
	}
	value, err := resolver.Resolve(ctx, actual)
	if err != nil {
		return "", &ExecutionError{
			Kind:    ErrorKindSecretResolution,
			Message: fmt.Sprintf("解析请求头 %s 的密钥引用失败: %v", header, err),
		}
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", &ExecutionError{Kind: ErrorKindSecretResolution, Message: fmt.Sprintf("请求头 %s 的密钥值包含非法换行或空字节", header)}
	}
	return value, nil
}

func validateProfileSecretRefs(profile Profile) []PlaybookIssue {
	var issues []PlaybookIssue
	for _, key := range sortedKeys(profile.SecretRefs) {
		ref := strings.TrimSpace(profile.SecretRefs[key])
		if strings.TrimSpace(key) == "" || ref == "" {
			issues = append(issues, PlaybookIssue{
				Code:       "missing_secret_ref",
				Capability: "",
				Message:    fmt.Sprintf("profile %q 的 secret_refs 条目 %q 缺少引用；请填写 env:NAME 或本地配置键", profile.Key, key),
			})
			continue
		}
		if _, err := ParseSecretRef(ref); err != nil {
			issues = append(issues, PlaybookIssue{
				Code:       "invalid_secret_ref",
				Capability: "",
				Message:    fmt.Sprintf("profile %q 的 secret_refs[%q] 无效: %v", profile.Key, key, err),
			})
		}
	}
	return issues
}

func validateAdapterHeaderRefs(profile Profile, adapter Adapter) []PlaybookIssue {
	var issues []PlaybookIssue
	for _, name := range sortedKeys(adapter.HeadersRef) {
		ref := strings.TrimSpace(adapter.HeadersRef[name])
		if strings.TrimSpace(name) == "" || ref == "" {
			issues = append(issues, PlaybookIssue{
				Code:       "missing_secret_ref",
				Capability: adapter.Capability,
				Message:    fmt.Sprintf("adapter %s 的 headers_ref 必须写明请求头与密钥引用", adapter.Key),
			})
			continue
		}
		if strings.ContainsAny(name, "\r\n:") {
			issues = append(issues, PlaybookIssue{
				Code:       "invalid_secret_ref",
				Capability: adapter.Capability,
				Message:    fmt.Sprintf("adapter %s 的请求头名 %q 无效", adapter.Key, name),
			})
			continue
		}
		actual := ref
		if profileRef, ok := profile.SecretRefs[ref]; ok && strings.TrimSpace(profileRef) != "" {
			actual = profileRef
		}
		if _, err := ParseSecretRef(actual); err != nil {
			issues = append(issues, PlaybookIssue{
				Code:       "invalid_secret_ref",
				Capability: adapter.Capability,
				Message:    fmt.Sprintf("adapter %s 的请求头 %s 密钥引用无效: %v", adapter.Key, name, err),
			})
		}
	}
	return issues
}

func uniqueStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
