package ops

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	ManifestFile       = "ops.toml"
	ManifestAPIVersion = "ops.silphium/v1"
)

// CapabilityPackage is a parsed ops.toml together with the content hash that
// binds capabilities and adapters to the installed package bytes.
type CapabilityPackage struct {
	APIVersion   string
	Name         string
	SourceSkill  string
	PackagePath  string
	PackageHash  string
	Capabilities []Capability
	Adapters     []Adapter
}

type rawManifest struct {
	APIVersion   string          `toml:"api_version"`
	Package      string          `toml:"package"`
	Capabilities []rawCapability `toml:"capabilities"`
	Adapters     []rawAdapter    `toml:"adapters"`
}

type rawCapability struct {
	Key          string `toml:"key"`
	Version      int    `toml:"version"`
	Name         string `toml:"name"`
	Description  string `toml:"description"`
	Effect       string `toml:"effect"`
	Risk         string `toml:"risk"`
	Idempotent   bool   `toml:"idempotent"`
	TimeoutSec   int    `toml:"timeout_sec"`
	InputSchema  any    `toml:"input_schema"`
	OutputSchema any    `toml:"output_schema"`
	Docs         string `toml:"docs"`
}

type rawAdapter struct {
	Key               string            `toml:"key"`
	Version           int               `toml:"version"`
	Capability        string            `toml:"capability"`
	CapabilityVersion int               `toml:"capability_version"`
	Kind              string            `toml:"kind"`
	Command           string            `toml:"command"`
	ArgsTemplate      []string          `toml:"args_template"`
	URL               string            `toml:"url"`
	Method            string            `toml:"method"`
	HeadersRef        map[string]string `toml:"headers_ref"`
	EnvAllowlist      []string          `toml:"env_allowlist"`
	Workdir           string            `toml:"workdir"`
	Mounts            []map[string]any  `toml:"mounts"`
	Network           string            `toml:"network"`
	Image             string            `toml:"image"`
	TimeoutSec        int               `toml:"timeout_sec"`
	MaxOutputBytes    int               `toml:"max_output_bytes"`
}

// LoadPackage reads dir/ops.toml when present. It returns found=false when the
// package does not declare ops capabilities.
func LoadPackage(dir, sourceSkill, packagePath string) (CapabilityPackage, bool, error) {
	manifestPath := filepath.Join(dir, ManifestFile)
	info, err := os.Lstat(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return CapabilityPackage{}, false, nil
	}
	if err != nil {
		return CapabilityPackage{}, false, fmt.Errorf("读取 %s 失败: %w", ManifestFile, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return CapabilityPackage{}, true, fmt.Errorf("%w: %s 必须是普通文件", ErrValidation, ManifestFile)
	}
	sourceSkill = strings.TrimSpace(sourceSkill)
	if sourceSkill == "" {
		return CapabilityPackage{}, true, fmt.Errorf("%w: 能力包缺少 source_skill（技能 key）", ErrValidation)
	}
	if strings.TrimSpace(packagePath) == "" {
		packagePath = dir
	}
	packagePath = filepath.Clean(packagePath)
	packageHash, err := HashPackage(dir)
	if err != nil {
		return CapabilityPackage{}, true, err
	}

	var raw rawManifest
	md, err := toml.DecodeFile(manifestPath, &raw)
	if err != nil {
		return CapabilityPackage{}, true, fmt.Errorf("%w: 解析 %s 失败: %v", ErrValidation, ManifestFile, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			if manifestSchemaKey(key) {
				continue
			}
			keys = append(keys, key.String())
		}
		if len(keys) > 0 {
			sort.Strings(keys)
			return CapabilityPackage{}, true, fmt.Errorf("%w: %s 含未支持字段: %s", ErrValidation, ManifestFile, strings.Join(keys, ", "))
		}
	}
	if got := strings.TrimSpace(raw.APIVersion); got != ManifestAPIVersion {
		return CapabilityPackage{}, true, fmt.Errorf("%w: %s api_version 必须为 %q，实际为 %q", ErrValidation, ManifestFile, ManifestAPIVersion, raw.APIVersion)
	}
	if strings.TrimSpace(raw.Package) == "" {
		return CapabilityPackage{}, true, fmt.Errorf("%w: %s 缺少 package 名称", ErrValidation, ManifestFile)
	}
	if len(raw.Capabilities) == 0 {
		return CapabilityPackage{}, true, fmt.Errorf("%w: %s 未声明任何 capability", ErrValidation, ManifestFile)
	}

	pkg := CapabilityPackage{
		APIVersion:  ManifestAPIVersion,
		Name:        strings.TrimSpace(raw.Package),
		SourceSkill: sourceSkill,
		PackagePath: packagePath,
		PackageHash: packageHash,
	}
	seenCaps := map[string]bool{}
	for i, item := range raw.Capabilities {
		inputSchema, err := decodeManifestSchema("input_schema", item.InputSchema)
		if err != nil {
			return CapabilityPackage{}, true, fmt.Errorf("%w: capabilities[%d] (%s): %v", ErrValidation, i, item.Key, err)
		}
		outputSchema, err := decodeManifestSchema("output_schema", item.OutputSchema)
		if err != nil {
			return CapabilityPackage{}, true, fmt.Errorf("%w: capabilities[%d] (%s): %v", ErrValidation, i, item.Key, err)
		}
		risk := strings.TrimSpace(item.Risk)
		if risk == "" {
			risk = "low"
		}
		cap := Capability{
			Key:          strings.TrimSpace(item.Key),
			Version:      item.Version,
			Name:         strings.TrimSpace(item.Name),
			Description:  item.Description,
			InputSchema:  inputSchema,
			OutputSchema: outputSchema,
			Effect:       strings.ToLower(strings.TrimSpace(item.Effect)),
			Risk:         strings.ToLower(risk),
			Idempotent:   item.Idempotent,
			TimeoutSec:   item.TimeoutSec,
			Docs:         strings.TrimSpace(item.Docs),
			SourceSkill:  pkg.SourceSkill,
			PackageHash:  pkg.PackageHash,
		}
		cap = normalizeCapabilityForPackage(cap)
		if err := validatePackageCapability(cap); err != nil {
			return CapabilityPackage{}, true, fmt.Errorf("capabilities[%d]: %w", i, err)
		}
		id := capabilityIdentity(cap.Key, cap.Version)
		if seenCaps[id] {
			return CapabilityPackage{}, true, fmt.Errorf("%w: %s 重复声明 capability %s@%d", ErrValidation, ManifestFile, cap.Key, cap.Version)
		}
		seenCaps[id] = true
		if err := validatePackageDoc(dir, cap.Docs); err != nil {
			return CapabilityPackage{}, true, fmt.Errorf("capabilities[%d]: %w", i, err)
		}
		pkg.Capabilities = append(pkg.Capabilities, cap)
	}

	seenAdapters := map[string]bool{}
	for i, item := range raw.Adapters {
		adapter := Adapter{
			Key:               strings.TrimSpace(item.Key),
			Version:           item.Version,
			Capability:        strings.TrimSpace(item.Capability),
			CapabilityVersion: item.CapabilityVersion,
			Kind:              strings.ToLower(strings.TrimSpace(item.Kind)),
			Command:           strings.TrimSpace(item.Command),
			ArgsTemplate:      item.ArgsTemplate,
			URL:               strings.TrimSpace(item.URL),
			Method:            strings.ToUpper(strings.TrimSpace(item.Method)),
			HeadersRef:        item.HeadersRef,
			EnvAllowlist:      item.EnvAllowlist,
			Workdir:           strings.TrimSpace(item.Workdir),
			Mounts:            item.Mounts,
			Network:           strings.TrimSpace(item.Network),
			Image:             strings.TrimSpace(item.Image),
			TimeoutSec:        item.TimeoutSec,
			MaxOutputBytes:    item.MaxOutputBytes,
			SourceSkill:       pkg.SourceSkill,
			PackagePath:       pkg.PackagePath,
			PackageHash:       pkg.PackageHash,
		}
		normalizeAdapterDefaults(&adapter)
		adapter = normalizeAdapterForPackage(adapter)
		if err := validatePackageAdapter(adapter); err != nil {
			return CapabilityPackage{}, true, fmt.Errorf("adapters[%d]: %w", i, err)
		}
		id := adapterIdentity(adapter.Key, adapter.Version)
		if seenAdapters[id] {
			return CapabilityPackage{}, true, fmt.Errorf("%w: %s 重复声明 adapter %s@%d", ErrValidation, ManifestFile, adapter.Key, adapter.Version)
		}
		seenAdapters[id] = true
		pkg.Adapters = append(pkg.Adapters, adapter)
	}
	return pkg, true, nil
}

// HashPackage hashes a package tree with the same file rules as CopyTree.
func HashPackage(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("读取能力包目录失败: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: 能力包路径不是目录: %s", ErrValidation, dir)
	}
	h := sha256.New()
	var lenBuf [8]byte
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: 能力包包含符号链接，拒绝注册: %s", ErrValidation, relSlash)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%w: 能力包包含非普通文件，拒绝注册: %s", ErrValidation, relSlash)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write([]byte(relSlash))
		h.Write([]byte{0})
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(data)))
		h.Write(lenBuf[:])
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func manifestSchemaKey(key []string) bool {
	for i := 0; i+1 < len(key); i++ {
		if key[i] != "capabilities" {
			continue
		}
		switch key[i+1] {
		case "input_schema", "output_schema":
			return true
		}
	}
	return false
}

func capabilityIdentity(key string, version int) string {
	return fmt.Sprintf("%s@%d", key, version)
}

func adapterIdentity(key string, version int) string {
	return fmt.Sprintf("%s@%d", key, version)
}

func decodeManifestSchema(field string, raw any) (map[string]any, error) {
	if raw == nil {
		return nil, nil
	}
	switch value := raw.(type) {
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return nil, fmt.Errorf("%s 不能为空字符串", field)
		}
		var schema map[string]any
		if err := json.Unmarshal([]byte(text), &schema); err != nil {
			return nil, fmt.Errorf("%s 不是合法 JSON 对象: %v", field, err)
		}
		if schema == nil {
			return nil, fmt.Errorf("%s 必须是 JSON 对象", field)
		}
		return schema, nil
	case map[string]any:
		return value, nil
	default:
		return nil, fmt.Errorf("%s 必须是 JSON 对象字符串或 TOML 表", field)
	}
}

func validatePackageCapability(c Capability) error {
	if err := validateCapability(c); err != nil {
		return err
	}
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("%w: capability %s@%d 缺少 name", ErrValidation, c.Key, c.Version)
	}
	switch c.Risk {
	case "", "low", "medium", "high":
	default:
		return fmt.Errorf("%w: capability %s@%d risk 必须是 low/medium/high，实际为 %q", ErrValidation, c.Key, c.Version, c.Risk)
	}
	if c.TimeoutSec < 0 {
		return fmt.Errorf("%w: capability %s@%d timeout_sec 不能为负数", ErrValidation, c.Key, c.Version)
	}
	if strings.TrimSpace(c.Docs) != "" {
		if err := validateRelativePackagePath(c.Docs); err != nil {
			return fmt.Errorf("%w: capability %s@%d docs %v", ErrValidation, c.Key, c.Version, err)
		}
	}
	return nil
}

func validatePackageAdapter(a Adapter) error {
	if err := validateAdapter(a); err != nil {
		return err
	}
	if a.TimeoutSec < 0 {
		return fmt.Errorf("%w: adapter %s@%d timeout_sec 不能为负数", ErrValidation, a.Key, a.Version)
	}
	if a.MaxOutputBytes < 0 {
		return fmt.Errorf("%w: adapter %s@%d max_output_bytes 不能为负数", ErrValidation, a.Key, a.Version)
	}
	for name, ref := range a.HeadersRef {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(ref) == "" {
			return fmt.Errorf("%w: adapter %s@%d headers_ref 必须是 header -> 非空 secret_ref", ErrValidation, a.Key, a.Version)
		}
	}
	return nil
}

func normalizeAdapterDefaults(a *Adapter) {
	if a.Kind == AdapterKindHTTP && a.Method == "" {
		a.Method = "GET"
	}
}

func validateRelativePackagePath(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("不能为空")
	}
	if strings.Contains(value, "\\") || filepath.IsAbs(value) || strings.HasPrefix(value, "/") {
		return fmt.Errorf("必须是包内相对路径: %s", value)
	}
	clean := filepath.Clean(filepath.FromSlash(value))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("不能指向包外: %s", value)
	}
	return nil
}

func validatePackageDoc(dir, docs string) error {
	if strings.TrimSpace(docs) == "" {
		return nil
	}
	if err := validateRelativePackagePath(docs); err != nil {
		return fmt.Errorf("%w: docs %v", ErrValidation, err)
	}
	path := filepath.Join(dir, filepath.FromSlash(strings.TrimSpace(docs)))
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: docs 指向的文件不存在: %s", ErrValidation, docs)
		}
		return fmt.Errorf("检查 docs 文件失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: docs 必须是包内普通文件: %s", ErrValidation, docs)
	}
	return nil
}
