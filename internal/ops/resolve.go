package ops

import (
	"context"
	"fmt"
	"strings"
)

// ResolvedBinding is a profile binding resolved to its immutable capability and
// adapter records for preflight and execution.
type ResolvedBinding struct {
	ProfileKey string     `json:"profile_key"`
	Project    string     `json:"project"`
	Env        string     `json:"env"`
	ProfileRev int        `json:"profile_rev"`
	Binding    Binding    `json:"binding"`
	Capability Capability `json:"capability"`
	Adapter    Adapter    `json:"adapter"`
}

// ResolveBinding resolves one capability binding of profileKey to its adapter.
func (s *Store) ResolveBinding(ctx context.Context, profileKey, capabilityKey string) (ResolvedBinding, error) {
	capabilityKey = strings.TrimSpace(capabilityKey)
	if capabilityKey == "" {
		return ResolvedBinding{}, fmt.Errorf("%w: 必须指定要解析的 capability key", ErrValidation)
	}
	profile, err := s.GetProfile(ctx, profileKey)
	if err != nil {
		if isNotFound(err) {
			return ResolvedBinding{}, fmt.Errorf("%w: profile %q 不存在；请先创建项目环境 profile", ErrNotFound, profileKey)
		}
		return ResolvedBinding{}, err
	}
	var matches []Binding
	for _, binding := range profile.Bindings {
		if binding.Capability == capabilityKey {
			matches = append(matches, binding)
		}
	}
	switch len(matches) {
	case 0:
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 未绑定 capability %q；请安装包含该 capability 的技能包，并在 profile bindings 中添加绑定", ErrNotFound, profile.Key, capabilityKey)
	case 1:
		return s.resolveProfileBinding(ctx, profile, matches[0])
	default:
		versions := make([]string, 0, len(matches))
		for _, binding := range matches {
			versions = append(versions, fmt.Sprintf("%d", binding.CapabilityVersion))
		}
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 为 capability %q 配置了多个绑定（版本 %s），请只保留一个", ErrValidation, profile.Key, capabilityKey, strings.Join(versions, ", "))
	}
}

// ResolveBindings resolves every binding declared on profileKey.
func (s *Store) ResolveBindings(ctx context.Context, profileKey string) ([]ResolvedBinding, error) {
	profile, err := s.GetProfile(ctx, profileKey)
	if err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("%w: profile %q 不存在；请先创建项目环境 profile", ErrNotFound, profileKey)
		}
		return nil, err
	}
	out := make([]ResolvedBinding, 0, len(profile.Bindings))
	for _, binding := range profile.Bindings {
		resolved, err := s.resolveProfileBinding(ctx, profile, binding)
		if err != nil {
			return nil, fmt.Errorf("解析 profile %q 的 capability %q 绑定失败: %w", profile.Key, binding.Capability, err)
		}
		out = append(out, resolved)
	}
	return out, nil
}

func (s *Store) resolveProfileBinding(ctx context.Context, profile Profile, binding Binding) (ResolvedBinding, error) {
	if strings.TrimSpace(binding.Capability) == "" || binding.CapabilityVersion <= 0 {
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 的 binding 缺少 capability 版本", ErrValidation, profile.Key)
	}
	if strings.TrimSpace(binding.Adapter) == "" || binding.AdapterVersion <= 0 {
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 的 capability %q 绑定缺少 adapter 版本；请重新绑定已安装的 adapter", ErrValidation, profile.Key, binding.Capability)
	}
	capability, err := s.GetCapability(ctx, binding.Capability, binding.CapabilityVersion)
	if err != nil {
		if isNotFound(err) {
			return ResolvedBinding{}, fmt.Errorf("%w: profile %q 绑定的 capability %s@%d 不存在；请重新安装能力包或更新 profile 绑定", ErrValidation, profile.Key, binding.Capability, binding.CapabilityVersion)
		}
		return ResolvedBinding{}, err
	}
	adapter, err := s.GetAdapter(ctx, binding.Adapter, binding.AdapterVersion)
	if err != nil {
		if isNotFound(err) {
			return ResolvedBinding{}, fmt.Errorf("%w: profile %q 绑定的 adapter %s@%d 不存在；请重新安装能力包或更新 profile 绑定", ErrValidation, profile.Key, binding.Adapter, binding.AdapterVersion)
		}
		return ResolvedBinding{}, err
	}
	if adapter.Capability != binding.Capability || adapter.CapabilityVersion != binding.CapabilityVersion {
		return ResolvedBinding{}, fmt.Errorf("%w: adapter %s@%d 实现的是 capability %s@%d，与绑定 %s@%d 不一致；请更新 profile 绑定",
			ErrValidation, adapter.Key, adapter.Version, adapter.Capability, adapter.CapabilityVersion,
			binding.Capability, binding.CapabilityVersion)
	}
	return ResolvedBinding{
		ProfileKey: profile.Key,
		Project:    profile.Project,
		Env:        profile.Env,
		ProfileRev: profile.Rev,
		Binding:    binding,
		Capability: capability,
		Adapter:    adapter,
	}, nil
}
