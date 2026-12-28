// Package skill handles agent skill packages (SKILL.md plus resources).
package skill

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const SkillFile = "SKILL.md"

// Metadata is the identity declared in a skill's frontmatter.
type Metadata struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Candidate is one discoverable skill directory.
type Candidate struct {
	Dir      string   `json:"dir"`
	Rel      string   `json:"rel"`
	Metadata Metadata `json:"metadata"`
}

// ParseFrontmatter reads name and description from a SKILL.md frontmatter
// block. Only the small YAML subset used by agent skills is supported.
func ParseFrontmatter(data []byte) (Metadata, error) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return Metadata{}, errors.New("SKILL.md 缺少 YAML frontmatter")
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" || strings.TrimSpace(lines[i]) == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return Metadata{}, errors.New("SKILL.md frontmatter 未闭合")
	}
	var meta Metadata
	for i := 1; i < end; i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, raw, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "name" && key != "description" {
			continue
		}
		value, consumed, err := parseFrontmatterValue(strings.TrimSpace(raw), lines[i+1:end], i+1)
		if err != nil {
			return Metadata{}, err
		}
		i += consumed
		switch key {
		case "name":
			meta.Name = strings.TrimSpace(value)
		case "description":
			meta.Description = strings.TrimSpace(value)
		}
	}
	if meta.Name == "" {
		return Metadata{}, errors.New("SKILL.md frontmatter 缺少 name")
	}
	return meta, nil
}

func parseFrontmatterValue(raw string, rest []string, lineNo int) (string, int, error) {
	if raw != "|" && raw != "|-" && raw != ">" && raw != ">-" {
		return unquoteFrontmatter(raw), 0, nil
	}
	folded := strings.HasPrefix(raw, ">")
	var parts []string
	consumed := 0
	for _, line := range rest {
		if strings.TrimSpace(line) == "" {
			parts = append(parts, "")
			consumed++
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			break
		}
		parts = append(parts, strings.TrimSpace(line))
		consumed++
	}
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 {
		return "", consumed, fmt.Errorf("SKILL.md 第 %d 行多行值缺少内容", lineNo)
	}
	if folded {
		return strings.Join(parts, " "), consumed, nil
	}
	return strings.Join(parts, "\n"), consumed, nil
}

func unquoteFrontmatter(value string) string {
	if len(value) >= 2 {
		if value[0] == '"' && value[len(value)-1] == '"' {
			if unquoted, err := unquoteDouble(value); err == nil {
				return unquoted
			}
		}
		if value[0] == '\'' && value[len(value)-1] == '\'' {
			return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
	}
	return value
}

func unquoteDouble(value string) (string, error) {
	var b strings.Builder
	for i := 1; i < len(value)-1; i++ {
		c := value[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(value)-1 {
			return "", errors.New("转义不完整")
		}
		switch value[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '\\', '"':
			b.WriteByte(value[i])
		default:
			b.WriteByte(value[i])
		}
	}
	return b.String(), nil
}

// LoadDir reads metadata from a directory containing SKILL.md.
func LoadDir(dir string) (Metadata, error) {
	path := filepath.Join(dir, SkillFile)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Metadata{}, fmt.Errorf("目录缺少 %s: %s", SkillFile, dir)
		}
		return Metadata{}, err
	}
	if info.IsDir() {
		return Metadata{}, fmt.Errorf("%s 不是文件: %s", SkillFile, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Metadata{}, err
	}
	return ParseFrontmatter(data)
}

// ValidateKey checks a skill key using the same shape as Bot keys.
func ValidateKey(key string) bool {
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

// Slug converts a display name into a skill key.
func Slug(value string) string {
	var b strings.Builder
	lastDash := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' {
			b.WriteByte(c)
			lastDash = false
			continue
		}
		if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-")
	}
	return out
}

// KeyFor derives the install key from frontmatter name, falling back to dir.
func KeyFor(meta Metadata, dir string) (string, error) {
	for _, candidate := range []string{meta.Name, filepath.Base(dir)} {
		if key := Slug(candidate); ValidateKey(key) {
			return key, nil
		}
	}
	return "", fmt.Errorf("无法从 %q 推导有效技能 key，请使用 --key 指定", meta.Name)
}

// Discover finds SKILL.md candidates under root without wandering into
// unrelated example trees when a conventional skills directory exists.
func Discover(root string) ([]Candidate, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if info.Name() != SkillFile {
			return nil, fmt.Errorf("技能源必须是目录或 %s: %s", SkillFile, root)
		}
		abs = filepath.Dir(abs)
		meta, err := LoadDir(abs)
		if err != nil {
			return nil, err
		}
		return []Candidate{{Dir: abs, Rel: ".", Metadata: meta}}, nil
	}
	if isFile(filepath.Join(abs, SkillFile)) {
		meta, err := LoadDir(abs)
		if err != nil {
			return nil, err
		}
		return []Candidate{{Dir: abs, Rel: ".", Metadata: meta}}, nil
	}
	rootDirs := []string{"skills", filepath.Join(".agents", "skills"), filepath.Join(".qoder", "skills"), filepath.Join(".claude", "skills"), filepath.Join(".opencode", "skills")}
	var found []Candidate
	for _, relRoot := range rootDirs {
		dir := filepath.Join(abs, relRoot)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			child := filepath.Join(dir, entry.Name())
			if !isFile(filepath.Join(child, SkillFile)) {
				continue
			}
			meta, err := LoadDir(child)
			if err != nil {
				return nil, err
			}
			rel, _ := filepath.Rel(abs, child)
			found = append(found, Candidate{Dir: child, Rel: filepath.ToSlash(rel), Metadata: meta})
		}
	}
	if len(found) > 0 {
		sortCandidates(found)
		return found, nil
	}
	err = filepath.WalkDir(abs, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if path != abs && (name == ".git" || name == "node_modules" || name == "vendor" || name == ".cache" || name == "dist" || name == "build") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != SkillFile {
			return nil
		}
		dir := filepath.Dir(path)
		meta, err := LoadDir(dir)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(abs, dir)
		found = append(found, Candidate{Dir: dir, Rel: filepath.ToSlash(rel), Metadata: meta})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("未找到 %s: %s", SkillFile, root)
	}
	sortCandidates(found)
	return found, nil
}

// Select resolves --path or picks the only discovered skill.
func Select(root, subpath string) (Candidate, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return Candidate{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Candidate{}, err
	}
	if strings.TrimSpace(subpath) != "" {
		if !info.IsDir() {
			return Candidate{}, fmt.Errorf("指定 --path 时技能源必须是仓库或目录: %s", root)
		}
		rel := filepath.Clean(subpath)
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return Candidate{}, fmt.Errorf("--path 不能超出技能源目录: %s", subpath)
		}
		target := filepath.Join(abs, rel)
		inside, err := filepath.Rel(abs, target)
		if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return Candidate{}, fmt.Errorf("--path 不能超出技能源目录: %s", subpath)
		}
		if !info.IsDir() && info.Name() == SkillFile {
			target = abs
		}
		if strings.EqualFold(filepath.Base(target), SkillFile) {
			target = filepath.Dir(target)
		}
		meta, err := LoadDir(target)
		if err != nil {
			return Candidate{}, err
		}
		relOut, _ := filepath.Rel(abs, target)
		return Candidate{Dir: target, Rel: filepath.ToSlash(relOut), Metadata: meta}, nil
	}
	candidates, err := Discover(abs)
	if err != nil {
		return Candidate{}, err
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	var lines []string
	for _, c := range candidates {
		lines = append(lines, fmt.Sprintf("  %s  (%s)", c.Rel, c.Metadata.Name))
	}
	return Candidate{}, fmt.Errorf("发现 %d 个技能，请用 --path 指定其中一个:\n%s", len(candidates), strings.Join(lines, "\n"))
}

func sortCandidates(items []Candidate) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Rel != items[j].Rel {
			return items[i].Rel < items[j].Rel
		}
		return items[i].Dir < items[j].Dir
	})
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// CopyTree copies a skill directory, skipping VCS metadata and refusing
// symlinks and special files so installs cannot pull in arbitrary host paths.
func CopyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("技能目录不是目录: %s", src)
	}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				if path == src {
					return nil
				}
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("技能目录包含符号链接，拒绝安装: %s", filepath.ToSlash(rel))
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("技能目录包含非普通文件，拒绝安装: %s", filepath.ToSlash(rel))
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		return copyFile(path, target, mode)
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// DefaultLibraryDir is ~/.agent/skills unless SILPHIUM_SKILLS_DIR overrides.
func DefaultLibraryDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("SILPHIUM_SKILLS_DIR")); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".agent", "skills"), nil
}

// StagedInstall is an install that can still be rolled back. Commit removes the
// backup of a replaced install; Rollback restores the previous directory or
// removes the new one.
type StagedInstall struct {
	Dest   string
	backup string
	done   bool
}

// Commit makes the staged install permanent.
func (s *StagedInstall) Commit() {
	if s == nil || s.done {
		return
	}
	s.done = true
	if s.backup != "" {
		_ = os.RemoveAll(s.backup)
	}
}

// Rollback reverses the staged install.
func (s *StagedInstall) Rollback() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	var errs []error
	if err := os.RemoveAll(s.Dest); err != nil {
		errs = append(errs, err)
	}
	if s.backup != "" {
		if err := os.Rename(s.backup, s.Dest); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// StageLibrary copies src into library/key and keeps the previous install
// aside so the caller can roll back after dependent registration succeeds.
func StageLibrary(libraryDir, key, src string, replace bool) (*StagedInstall, error) {
	if !ValidateKey(key) {
		return nil, fmt.Errorf("无效技能 key: %s", key)
	}
	if err := os.MkdirAll(libraryDir, 0o700); err != nil {
		return nil, err
	}
	dest := filepath.Join(libraryDir, key)
	hadDest := false
	if _, err := os.Stat(dest); err == nil {
		if !replace {
			return nil, fmt.Errorf("技能已安装: %s（使用 --force 覆盖）", key)
		}
		hadDest = true
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	tmp, err := os.MkdirTemp(libraryDir, ".install-"+key+"-")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := CopyTree(src, tmp); err != nil {
		return nil, err
	}
	backup := ""
	if hadDest {
		backup = tmp + ".old"
		if err := os.Rename(dest, backup); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dest)
		}
		return nil, err
	}
	cleanup = false
	return &StagedInstall{Dest: dest, backup: backup}, nil
}

// InstallLibrary copies src into library/key atomically, replacing an
// existing install when replace is true.
func InstallLibrary(libraryDir, key, src string, replace bool) (string, error) {
	staged, err := StageLibrary(libraryDir, key, src, replace)
	if err != nil {
		return "", err
	}
	staged.Commit()
	return staged.Dest, nil
}

// RemoveLibrary deletes an installed skill directory.
func RemoveLibrary(libraryDir, key string) error {
	if !ValidateKey(key) {
		return fmt.Errorf("无效技能 key: %s", key)
	}
	dest := filepath.Join(libraryDir, key)
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	return nil
}

// LooksRemote reports whether source should be fetched with git.
func LooksRemote(source string) bool {
	source = strings.TrimSpace(source)
	if strings.HasPrefix(source, "git@") || strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "ssh://") {
		return true
	}
	return strings.HasSuffix(strings.TrimRight(source, "/"), ".git")
}

// PrepareSource returns a local directory for source. Remote git URLs are
// shallow-cloned into a temporary directory and cleaned up by the callback.
func PrepareSource(source string) (string, func(), error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", nil, errors.New("技能源不能为空")
	}
	local, err := filepath.Abs(source)
	if err == nil {
		if _, statErr := os.Stat(local); statErr == nil {
			return local, func() {}, nil
		}
	}
	if !LooksRemote(source) {
		return "", nil, fmt.Errorf("技能源不存在: %s", source)
	}
	tmp, err := os.MkdirTemp("", "silphium-skill-*")
	if err != nil {
		return "", nil, err
	}
	repo := filepath.Join(tmp, "repo")
	cmd := exec.Command("git", "clone", "--depth", "1", "--", source, repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmp)
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", nil, fmt.Errorf("克隆技能仓库失败: %s", msg)
	}
	return repo, func() { _ = os.RemoveAll(tmp) }, nil
}

// ReadSkillDocument returns the raw SKILL.md content for display.
func ReadSkillDocument(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, SkillFile))
	if err != nil {
		return "", err
	}
	return string(data), nil
}
