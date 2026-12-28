package ops

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2"

	"github.com/eomecon/silphium/internal/store"
)

// PackageRegistration is the result of registering a capability package.
type PackageRegistration struct {
	Package              string       `json:"package"`
	SourceSkill          string       `json:"source_skill"`
	PackagePath          string       `json:"package_path"`
	PackageHash          string       `json:"package_hash"`
	Capabilities         []Capability `json:"capabilities"`
	Adapters             []Adapter    `json:"adapters"`
	CapabilitiesCreated  int          `json:"capabilities_created"`
	CapabilitiesExisting int          `json:"capabilities_existing"`
	AdaptersCreated      int          `json:"adapters_created"`
	AdaptersExisting     int          `json:"adapters_existing"`
}

type packageCapabilityPlan struct {
	index    int
	value    Capability
	existing bool
}

type packageAdapterPlan struct {
	index    int
	value    Adapter
	existing bool
}

type packageReturnRef struct {
	queryIndex int
	planIndex  int
}

func defaultCreatedBy(actor Actor) string {
	for _, value := range []string{actor.BotKey, actor.SessionID} {
		if v := strings.TrimSpace(value); v != "" {
			return v
		}
	}
	return "cli"
}

func normalizeCapabilityForPackage(c Capability) Capability {
	if len(c.InputSchema) == 0 {
		c.InputSchema = nil
	}
	if len(c.OutputSchema) == 0 {
		c.OutputSchema = nil
	}
	if c.Risk == "" {
		c.Risk = "low"
	}
	return c
}

func normalizeAdapterForPackage(a Adapter) Adapter {
	normalizeAdapterDefaults(&a)
	if a.ArgsTemplate == nil {
		a.ArgsTemplate = []string{}
	}
	if a.EnvAllowlist == nil {
		a.EnvAllowlist = []string{}
	}
	if len(a.HeadersRef) == 0 {
		a.HeadersRef = nil
	}
	if len(a.Mounts) == 0 {
		a.Mounts = nil
	}
	return a
}

// RegisterPackage validates and registers every new capability and adapter in
// one transaction. Identical declarations are idempotent; conflicting versions
// fail before anything is written.
func (s *Store) RegisterPackage(ctx context.Context, pkg CapabilityPackage, actor Actor) (PackageRegistration, error) {
	if pkg.APIVersion != ManifestAPIVersion {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包 api_version 必须为 %q", ErrValidation, ManifestAPIVersion)
	}
	pkg.Name = strings.TrimSpace(pkg.Name)
	pkg.SourceSkill = strings.TrimSpace(pkg.SourceSkill)
	pkg.PackagePath = strings.TrimSpace(pkg.PackagePath)
	pkg.PackageHash = strings.TrimSpace(pkg.PackageHash)
	if pkg.Name == "" {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包缺少 package 名称", ErrValidation)
	}
	if pkg.SourceSkill == "" {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包缺少 source_skill", ErrValidation)
	}
	if pkg.PackagePath == "" {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包缺少 package_path", ErrValidation)
	}
	if pkg.PackageHash == "" {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包缺少 package_hash", ErrValidation)
	}
	if len(pkg.Capabilities) == 0 {
		return PackageRegistration{}, fmt.Errorf("%w: 能力包未声明任何 capability", ErrValidation)
	}

	createdBy := defaultCreatedBy(actor)
	caps := make([]Capability, len(pkg.Capabilities))
	seenCaps := map[string]bool{}
	for i, item := range pkg.Capabilities {
		item.Key = strings.TrimSpace(item.Key)
		item.Name = strings.TrimSpace(item.Name)
		item.Effect = strings.ToLower(strings.TrimSpace(item.Effect))
		item.Risk = strings.ToLower(strings.TrimSpace(item.Risk))
		item.Docs = strings.TrimSpace(item.Docs)
		item.SourceSkill = pkg.SourceSkill
		item.PackageHash = pkg.PackageHash
		item = normalizeCapabilityForPackage(item)
		if strings.TrimSpace(item.CreatedBy) == "" {
			item.CreatedBy = createdBy
		}
		if err := validatePackageCapability(item); err != nil {
			return PackageRegistration{}, fmt.Errorf("capabilities[%d]: %w", i, err)
		}
		id := capabilityIdentity(item.Key, item.Version)
		if seenCaps[id] {
			return PackageRegistration{}, fmt.Errorf("%w: 能力包重复声明 capability %s@%d", ErrValidation, item.Key, item.Version)
		}
		seenCaps[id] = true
		caps[i] = item
	}

	adapters := make([]Adapter, len(pkg.Adapters))
	seenAdapters := map[string]bool{}
	for i, item := range pkg.Adapters {
		item.Key = strings.TrimSpace(item.Key)
		item.Capability = strings.TrimSpace(item.Capability)
		item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
		item.Command = strings.TrimSpace(item.Command)
		item.URL = strings.TrimSpace(item.URL)
		item.Method = strings.ToUpper(strings.TrimSpace(item.Method))
		item.Workdir = strings.TrimSpace(item.Workdir)
		item.Network = strings.TrimSpace(item.Network)
		item.Image = strings.TrimSpace(item.Image)
		item.SourceSkill = pkg.SourceSkill
		item.PackagePath = pkg.PackagePath
		item.PackageHash = pkg.PackageHash
		item = normalizeAdapterForPackage(item)
		if strings.TrimSpace(item.CreatedBy) == "" {
			item.CreatedBy = createdBy
		}
		if err := validatePackageAdapter(item); err != nil {
			return PackageRegistration{}, fmt.Errorf("adapters[%d]: %w", i, err)
		}
		id := adapterIdentity(item.Key, item.Version)
		if seenAdapters[id] {
			return PackageRegistration{}, fmt.Errorf("%w: 能力包重复声明 adapter %s@%d", ErrValidation, item.Key, item.Version)
		}
		seenAdapters[id] = true
		adapters[i] = item
	}

	capPlans := make([]packageCapabilityPlan, len(caps))
	declaredCaps := map[string]bool{}
	for i, c := range caps {
		declaredCaps[capabilityIdentity(c.Key, c.Version)] = true
		existing, err := s.GetCapability(ctx, c.Key, c.Version)
		if err == nil {
			if !sameCapability(existing, c) {
				return PackageRegistration{}, fmt.Errorf("%w: 能力包 %q 的 capability %s@%d 与已注册内容冲突", ErrExists, pkg.Name, c.Key, c.Version)
			}
			capPlans[i] = packageCapabilityPlan{index: i, value: existing, existing: true}
			continue
		}
		if !isNotFound(err) {
			return PackageRegistration{}, err
		}
		capPlans[i] = packageCapabilityPlan{index: i, value: c}
	}

	adapterPlans := make([]packageAdapterPlan, len(adapters))
	for i, a := range adapters {
		existing, err := s.GetAdapter(ctx, a.Key, a.Version)
		if err == nil {
			if !sameAdapter(existing, a) {
				return PackageRegistration{}, fmt.Errorf("%w: 能力包 %q 的 adapter %s@%d 与已注册内容冲突", ErrExists, pkg.Name, a.Key, a.Version)
			}
			adapterPlans[i] = packageAdapterPlan{index: i, value: existing, existing: true}
			continue
		}
		if !isNotFound(err) {
			return PackageRegistration{}, err
		}
		adapterPlans[i] = packageAdapterPlan{index: i, value: a}
	}

	for i, plan := range adapterPlans {
		a := plan.value
		if declaredCaps[capabilityIdentity(a.Capability, a.CapabilityVersion)] {
			continue
		}
		if _, err := s.GetCapability(ctx, a.Capability, a.CapabilityVersion); err != nil {
			if isNotFound(err) {
				return PackageRegistration{}, fmt.Errorf("%w: adapters[%d] 指向的 capability %s@%d 不存在", ErrValidation, i, a.Capability, a.CapabilityVersion)
			}
			return PackageRegistration{}, err
		}
	}

	reg := PackageRegistration{
		Package:      pkg.Name,
		SourceSkill:  pkg.SourceSkill,
		PackagePath:  pkg.PackagePath,
		PackageHash:  pkg.PackageHash,
		Capabilities: make([]Capability, len(capPlans)),
		Adapters:     make([]Adapter, len(adapterPlans)),
	}
	for i, plan := range capPlans {
		reg.Capabilities[i] = plan.value
		if plan.existing {
			reg.CapabilitiesExisting++
		} else {
			reg.CapabilitiesCreated++
		}
	}
	for i, plan := range adapterPlans {
		reg.Adapters[i] = plan.value
		if plan.existing {
			reg.AdaptersExisting++
		} else {
			reg.AdaptersCreated++
		}
	}
	if reg.CapabilitiesCreated == 0 && reg.AdaptersCreated == 0 {
		return reg, nil
	}

	now := time.Now().UTC()
	var queries []surrealdb.QueryStmt
	var capReturns []packageReturnRef
	var adapterReturns []packageReturnRef
	addStmt := func(sql string, vars map[string]any) int {
		idx := len(queries)
		queries = append(queries, surrealdb.QueryStmt{SQL: sql, Vars: vars})
		return idx
	}
	addStmt(`BEGIN TRANSACTION;`, map[string]any{})

	for i, plan := range capPlans {
		if plan.existing {
			continue
		}
		c := plan.value
		tag := fmt.Sprintf("c%d", i)
		p := func(name string) string { return tag + "_" + name }
		vars := map[string]any{
			p("key"): c.Key, p("version"): c.Version, p("name"): c.Name,
			p("description"): c.Description,
			p("hasInput"):    len(c.InputSchema) > 0, p("inputSchema"): optionalValue(len(c.InputSchema) > 0, c.InputSchema),
			p("hasOutput"): len(c.OutputSchema) > 0, p("outputSchema"): optionalValue(len(c.OutputSchema) > 0, c.OutputSchema),
			p("effect"): c.Effect, p("risk"): c.Risk, p("idempotent"): c.Idempotent,
			p("timeoutSec"): c.TimeoutSec, p("docs"): c.Docs, p("sourceSkill"): c.SourceSkill,
			p("packageHash"): c.PackageHash, p("createdAt"): now, p("createdBy"): c.CreatedBy,
			"now": now,
		}
		sql := fmt.Sprintf(`LET $row_%s = (CREATE ops_capability SET key = $%s, version = $%s,
			name = $%s, description = $%s,
			input_schema = IF $%s THEN $%s ELSE NONE END,
			output_schema = IF $%s THEN $%s ELSE NONE END,
			effect = $%s, risk = $%s, idempotent = $%s,
			timeout_sec = $%s, docs = $%s, source_skill = $%s,
			package_hash = $%s, created_at = $%s, created_by = $%s
			RETURN AFTER);`,
			tag, p("key"), p("version"), p("name"), p("description"),
			p("hasInput"), p("inputSchema"), p("hasOutput"), p("outputSchema"),
			p("effect"), p("risk"), p("idempotent"), p("timeoutSec"), p("docs"),
			p("sourceSkill"), p("packageHash"), p("createdAt"), p("createdBy"))
		addStmt(sql, vars)
		queries = append(queries, eventStmtWithSuffix(eventSpec{
			Kind: EventCapabilityRegistered, Actor: actor,
			Payload: map[string]any{"key": c.Key, "version": c.Version, "package": pkg.Name, "package_hash": pkg.PackageHash},
		}, vars, "_"+tag))
	}

	for i, plan := range adapterPlans {
		if plan.existing {
			continue
		}
		a := plan.value
		tag := fmt.Sprintf("a%d", i)
		p := func(name string) string { return tag + "_" + name }
		vars := map[string]any{
			p("key"): a.Key, p("version"): a.Version, p("capability"): a.Capability,
			p("capabilityVersion"): a.CapabilityVersion, p("kind"): a.Kind, p("command"): a.Command,
			p("argsTemplate"): a.ArgsTemplate, p("url"): a.URL, p("method"): a.Method,
			p("hasHeadersRef"): len(a.HeadersRef) > 0, p("headersRef"): stringMapAny(a.HeadersRef),
			p("envAllowlist"): a.EnvAllowlist, p("workdir"): a.Workdir,
			p("hasMounts"): len(a.Mounts) > 0, p("mounts"): a.Mounts,
			p("network"): a.Network, p("image"): a.Image, p("timeoutSec"): a.TimeoutSec,
			p("maxOutputBytes"): a.MaxOutputBytes, p("sourceSkill"): a.SourceSkill,
			p("packagePath"): a.PackagePath, p("packageHash"): a.PackageHash,
			p("createdAt"): now, p("createdBy"): a.CreatedBy,
			"now": now,
		}
		if a.Mounts == nil {
			vars[p("mounts")] = []map[string]any{}
		}
		sql := fmt.Sprintf(`LET $row_%s = (CREATE ops_adapter SET key = $%s, version = $%s,
			capability = $%s, capability_version = $%s,
			kind = $%s, command = $%s, args_template = $%s,
			url = $%s, method = $%s,
			headers_ref = IF $%s THEN $%s ELSE NONE END,
			env_allowlist = $%s, workdir = $%s,
			mounts = IF $%s THEN $%s ELSE NONE END,
			network = $%s, image = $%s, timeout_sec = $%s,
			max_output_bytes = $%s, source_skill = $%s,
			package_path = $%s, package_hash = $%s,
			created_at = $%s, created_by = $%s RETURN AFTER);`,
			tag, p("key"), p("version"), p("capability"), p("capabilityVersion"),
			p("kind"), p("command"), p("argsTemplate"), p("url"), p("method"),
			p("hasHeadersRef"), p("headersRef"), p("envAllowlist"), p("workdir"),
			p("hasMounts"), p("mounts"), p("network"), p("image"), p("timeoutSec"),
			p("maxOutputBytes"), p("sourceSkill"), p("packagePath"), p("packageHash"),
			p("createdAt"), p("createdBy"))
		addStmt(sql, vars)
		queries = append(queries, eventStmtWithSuffix(eventSpec{
			Kind: EventAdapterRegistered, Actor: actor,
			Payload: map[string]any{
				"key": a.Key, "version": a.Version, "capability": a.Capability,
				"capability_version": a.CapabilityVersion, "package": pkg.Name,
				"package_hash": pkg.PackageHash,
			},
		}, vars, "_"+tag))
	}

	addStmt(`COMMIT TRANSACTION;`, map[string]any{})
	for i, plan := range capPlans {
		if plan.existing {
			continue
		}
		tag := fmt.Sprintf("c%d", i)
		idx := addStmt(fmt.Sprintf(`RETURN $row_%s;`, tag), map[string]any{})
		capReturns = append(capReturns, packageReturnRef{queryIndex: idx, planIndex: i})
	}
	for i, plan := range adapterPlans {
		if plan.existing {
			continue
		}
		tag := fmt.Sprintf("a%d", i)
		idx := addStmt(fmt.Sprintf(`RETURN $row_%s;`, tag), map[string]any{})
		adapterReturns = append(adapterReturns, packageReturnRef{queryIndex: idx, planIndex: i})
	}

	if err := store.QueryRaw(ctx, s.db, &queries); err != nil {
		return PackageRegistration{}, mapQueryError(err)
	}
	if err := txFailure(queries); err != nil {
		return PackageRegistration{}, mapQueryError(err)
	}
	for _, ref := range capReturns {
		var rows []capabilityRow
		if err := queries[ref.queryIndex].GetResult(&rows); err != nil {
			return PackageRegistration{}, fmt.Errorf("解码 capability 注册结果失败: %w", err)
		}
		if len(rows) == 0 {
			return PackageRegistration{}, fmt.Errorf("创建 capability 后未返回行")
		}
		created := rows[0].capability()
		capPlans[ref.planIndex].value = created
		reg.Capabilities[ref.planIndex] = created
	}
	for _, ref := range adapterReturns {
		var rows []adapterRow
		if err := queries[ref.queryIndex].GetResult(&rows); err != nil {
			return PackageRegistration{}, fmt.Errorf("解码 adapter 注册结果失败: %w", err)
		}
		if len(rows) == 0 {
			return PackageRegistration{}, fmt.Errorf("创建 adapter 后未返回行")
		}
		created := rows[0].adapter()
		adapterPlans[ref.planIndex].value = created
		reg.Adapters[ref.planIndex] = created
	}
	return reg, nil
}
