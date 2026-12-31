package cmdb

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	keyRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{1,63}$`)
	labelKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,31}$`)
)

func validateKey(key string) error {
	if !keyRe.MatchString(key) {
		return fmt.Errorf("%w: key %q 必须匹配 ^[a-z0-9][a-z0-9:._-]{1,63}$（2–64 字符，小写）", ErrValidation, key)
	}
	return nil
}

func validateCIType(t string) error {
	if !slices.Contains(CITypes, t) {
		return fmt.Errorf("%w: type %q 不在白名单 %v 内", ErrValidation, t, CITypes)
	}
	return nil
}

func validateRelName(rel string) error {
	if !slices.Contains(Rels, rel) {
		return fmt.Errorf("%w: rel %q 不在白名单 %v 内", ErrValidation, rel, Rels)
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// validateFreeField trims project / env / owner and enforces the shared rule:
// ≤ 64 characters, no control characters (R3: free-form, no whitelist).
func validateFreeField(name, value string) (string, error) {
	v := strings.TrimSpace(value)
	if utf8.RuneCountInString(v) > 64 {
		return "", fmt.Errorf("%w: %s 超过 64 字符", ErrValidation, name)
	}
	if hasControl(v) {
		return "", fmt.Errorf("%w: %s 含控制字符", ErrValidation, name)
	}
	return v, nil
}

func validateName(key, name string) (string, error) {
	v := strings.TrimSpace(name)
	if v == "" {
		v = key
	}
	if utf8.RuneCountInString(v) > 120 {
		return "", fmt.Errorf("%w: name 超过 120 字符", ErrValidation)
	}
	if hasControl(v) {
		return "", fmt.Errorf("%w: name 含控制字符", ErrValidation)
	}
	return v, nil
}

func validateLabels(labels map[string]string) (map[string]string, error) {
	if len(labels) > 32 {
		return nil, fmt.Errorf("%w: labels 超过 32 项", ErrValidation)
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		if !labelKeyRe.MatchString(k) {
			return nil, fmt.Errorf("%w: label 键 %q 必须匹配 ^[a-z0-9][a-z0-9._/-]{0,31}$", ErrValidation, k)
		}
		if utf8.RuneCountInString(v) > 64 {
			return nil, fmt.Errorf("%w: label %q 的值超过 64 字符", ErrValidation, k)
		}
		if hasControl(v) {
			return nil, fmt.Errorf("%w: label %q 的值含控制字符", ErrValidation, k)
		}
		out[k] = v
	}
	return out, nil
}

// validateAttrs enforces C3: flat scalars only (string ≤ 256 / number / bool);
// nested objects and arrays are rejected so discovered facts cannot smuggle
// arbitrary structure into the ledger.
func validateAttrs(attrs map[string]any) (map[string]any, error) {
	if len(attrs) > 32 {
		return nil, fmt.Errorf("%w: attrs 超过 32 项", ErrValidation)
	}
	out := make(map[string]any, len(attrs))
	for k, v := range attrs {
		key := strings.TrimSpace(k)
		if key == "" || utf8.RuneCountInString(key) > 64 || hasControl(key) {
			return nil, fmt.Errorf("%w: attr 键 %q 无效", ErrValidation, k)
		}
		switch val := v.(type) {
		case string:
			if utf8.RuneCountInString(val) > 256 {
				return nil, fmt.Errorf("%w: attr %q 的字符串值超过 256 字符", ErrValidation, key)
			}
			if hasControl(val) {
				return nil, fmt.Errorf("%w: attr %q 的值含控制字符", ErrValidation, key)
			}
			out[key] = val
		case bool:
			out[key] = val
		case float64:
			if math.IsNaN(val) || math.IsInf(val, 0) {
				return nil, fmt.Errorf("%w: attr %q 的数值无效", ErrValidation, key)
			}
			out[key] = val
		case float32:
			f := float64(val)
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("%w: attr %q 的数值无效", ErrValidation, key)
			}
			out[key] = f
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
			out[key] = val
		default:
			return nil, fmt.Errorf("%w: attr %q 的值只能是 string / 数值 / 布尔（不支持 %T）", ErrValidation, key, v)
		}
	}
	return out, nil
}

// validateCI normalises and validates a CI to be created. Rev / Status /
// Source are not taken from the caller: CreateCI always starts at rev 1,
// active, manual.
func validateCI(ci *CI) error {
	if err := validateKey(ci.Key); err != nil {
		return err
	}
	if err := validateCIType(ci.Type); err != nil {
		return err
	}
	name, err := validateName(ci.Key, ci.Name)
	if err != nil {
		return err
	}
	ci.Name = name
	if ci.Project, err = validateFreeField("project", ci.Project); err != nil {
		return err
	}
	if ci.Env, err = validateFreeField("env", ci.Env); err != nil {
		return err
	}
	if ci.Owner, err = validateFreeField("owner", ci.Owner); err != nil {
		return err
	}
	if ci.Labels, err = validateLabels(ci.Labels); err != nil {
		return err
	}
	if ci.Attrs, err = validateAttrs(ci.Attrs); err != nil {
		return err
	}
	ci.Status = StatusActive
	ci.Source = SourceManual
	ci.Rev = 1
	return nil
}

// validatePatch normalises a partial update. rev must be ≥ 1, and the
// immutable identity fields (key / type / source) may not be present.
func validatePatch(key string, p CIPatch, rev int) (CIPatch, error) {
	if rev < 1 {
		return CIPatch{}, fmt.Errorf("%w: rev 必须 ≥ 1", ErrValidation)
	}
	if p.Key != nil {
		return CIPatch{}, fmt.Errorf("%w: 不允许修改 key", ErrValidation)
	}
	if p.Type != nil {
		return CIPatch{}, fmt.Errorf("%w: 不允许修改 type", ErrValidation)
	}
	if p.Source != nil {
		return CIPatch{}, fmt.Errorf("%w: 不允许修改 source", ErrValidation)
	}
	if p.Name != nil {
		name, nerr := validateName(key, *p.Name)
		if nerr != nil {
			return CIPatch{}, nerr
		}
		p.Name = &name
	}
	if p.Project != nil {
		v, verr := validateFreeField("project", *p.Project)
		if verr != nil {
			return CIPatch{}, verr
		}
		p.Project = &v
	}
	if p.Env != nil {
		v, verr := validateFreeField("env", *p.Env)
		if verr != nil {
			return CIPatch{}, verr
		}
		p.Env = &v
	}
	if p.Owner != nil {
		v, verr := validateFreeField("owner", *p.Owner)
		if verr != nil {
			return CIPatch{}, verr
		}
		p.Owner = &v
	}
	if p.Labels != nil {
		labels, lerr := validateLabels(*p.Labels)
		if lerr != nil {
			return CIPatch{}, lerr
		}
		p.Labels = &labels
	}
	if p.Attrs != nil {
		attrs, aerr := validateAttrs(*p.Attrs)
		if aerr != nil {
			return CIPatch{}, aerr
		}
		p.Attrs = &attrs
	}
	return p, nil
}

// validateStatus checks a SetStatus target value.
func validateStatus(status string) error {
	if status != StatusActive && status != StatusRetired {
		return fmt.Errorf("%w: status %q 只能是 active 或 retired", ErrValidation, status)
	}
	return nil
}

func validateConfidence(c float64) error {
	if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 || c > 1 {
		return fmt.Errorf("%w: confidence 必须在 [0, 1] 内", ErrValidation)
	}
	return nil
}

// validateRel validates a relation edge's endpoints and predicate.
func validateRel(from, rel, to string) error {
	if err := validateKey(from); err != nil {
		return fmt.Errorf("%w: from: %v", ErrValidation, err)
	}
	if err := validateKey(to); err != nil {
		return fmt.Errorf("%w: to: %v", ErrValidation, err)
	}
	if err := validateRelName(rel); err != nil {
		return err
	}
	if from == to {
		return fmt.Errorf("%w: 禁止自环（from 与 to 相同）", ErrValidation)
	}
	return nil
}

// validateLink validates the reference kind / key / role of a link.
func validateLink(ciKey, refKind, refKey, role string) (string, string, string, string, error) {
	if err := validateKey(ciKey); err != nil {
		return "", "", "", "", err
	}
	if refKind != RefAccessTarget && refKind != RefDoc {
		return "", "", "", "", fmt.Errorf("%w: ref_kind %q 只能取 access_target 或 doc", ErrValidation, refKind)
	}
	refKey = strings.TrimSpace(refKey)
	if refKey == "" || utf8.RuneCountInString(refKey) > 160 || hasControl(refKey) {
		return "", "", "", "", fmt.Errorf("%w: ref_key 必须为 1–160 字符且不含控制字符", ErrValidation)
	}
	role = strings.TrimSpace(role)
	if utf8.RuneCountInString(role) > 32 || hasControl(role) {
		return "", "", "", "", fmt.Errorf("%w: role 超过 32 字符或含控制字符", ErrValidation)
	}
	return ciKey, refKind, refKey, role, nil
}
