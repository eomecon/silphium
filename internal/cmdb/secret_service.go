package cmdb

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// SetSecret creates or rotates the secret (ciKey, name). The plaintext value
// is sealed before it reaches the store; only metadata and a fingerprint are
// returned and appended to the event log. Writing to an unknown CI is
// ErrNotFound and to a retired CI is ErrRetired.
func (s *Service) SetSecret(ctx context.Context, actor, ciKey, name, kind, value string) (SecretMeta, error) {
	if err := validateKey(ciKey); err != nil {
		return SecretMeta{}, err
	}
	if err := validateSecretName(name); err != nil {
		return SecretMeta{}, err
	}
	kind, err := normalizeSecretKind(kind)
	if err != nil {
		return SecretMeta{}, err
	}
	if value == "" {
		return SecretMeta{}, fmt.Errorf("%w: 密钥值不能为空", ErrValidation)
	}
	if len(value) > MaxSecretValueBytes {
		return SecretMeta{}, fmt.Errorf("%w: 密钥值超过 %d 字节上限", ErrValidation, MaxSecretValueBytes)
	}
	if len(s.opts.SecretKey) == 0 {
		return SecretMeta{}, fmt.Errorf("%w: 未配置主密钥（access master key）", ErrSecretUnavailable)
	}
	ci, err := s.st.GetCI(ctx, ciKey)
	if err != nil {
		return SecretMeta{}, err
	}
	if ci.Status == StatusRetired {
		return SecretMeta{}, fmt.Errorf("%w: %s 已下线，不能写入密钥", ErrRetired, ciKey)
	}
	sealed, fingerprint, err := sealSecretValue(s.opts.SecretKey, ciKey, name, value)
	if err != nil {
		return SecretMeta{}, err
	}
	now := s.now()
	actor = actorOr(actor)
	row, err := s.st.UpdateSecret(ctx, ciKey, name, kind, sealed, fingerprint, actor, now)
	rotated := err == nil
	if errors.Is(err, ErrNotFound) {
		row, err = s.st.CreateSecret(ctx, secretRow{
			CIKey: ciKey, Name: name, Kind: kind, Sealed: sealed, Fingerprint: fingerprint, Rev: 1,
			CreatedAt: now, CreatedBy: actor, UpdatedAt: now, UpdatedBy: actor,
		})
		if errors.Is(err, ErrConflict) {
			// Another writer created the same entry between our update and
			// create; fall back to a rotation so the last write wins.
			row, err = s.st.UpdateSecret(ctx, ciKey, name, kind, sealed, fingerprint, actor, now)
			rotated = err == nil
		}
	}
	if err != nil {
		return SecretMeta{}, err
	}
	evKind := EventSecretAdded
	if rotated {
		evKind = EventSecretRotated
	}
	s.appendEvent(ctx, Event{CIKey: ciKey, Kind: evKind, Actor: actor, Detail: map[string]any{
		"name": name, "kind": kind, "fingerprint": fingerprint, "rev": row.Rev,
	}, At: now})
	return row.meta(), nil
}

// ListSecrets returns the metadata of every secret owned by one CI. The
// values and ciphertexts never leave the store through this path.
func (s *Service) ListSecrets(ctx context.Context, ciKey string) ([]SecretMeta, error) {
	if err := validateKey(ciKey); err != nil {
		return nil, err
	}
	if _, err := s.st.GetCI(ctx, ciKey); err != nil {
		return nil, err
	}
	rows, err := s.st.ListSecrets(ctx, ciKey)
	if err != nil {
		return nil, err
	}
	out := make([]SecretMeta, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.meta())
	}
	return out, nil
}

// DeleteSecret removes one secret and records a secret_deleted event.
func (s *Service) DeleteSecret(ctx context.Context, actor, ciKey, name string) error {
	if err := validateKey(ciKey); err != nil {
		return err
	}
	if err := validateSecretName(name); err != nil {
		return err
	}
	row, err := s.st.DeleteSecret(ctx, ciKey, name)
	if err != nil {
		return err
	}
	s.appendEvent(ctx, Event{CIKey: ciKey, Kind: EventSecretDeleted, Actor: actorOr(actor), Detail: map[string]any{
		"name": name, "kind": row.Kind, "rev": row.Rev,
	}, At: s.now()})
	return nil
}

// ResolveSecret decrypts one stored secret for the execution path (access /
// ops secret resolution). It is the single reader of the plaintext and is
// deliberately not reachable from any HTTP or MCP surface.
func (s *Service) ResolveSecret(ctx context.Context, ciKey, name string) (string, error) {
	_, value, err := s.resolveSealed(ctx, ciKey, name)
	return value, err
}

// ResolveSecretForTarget is ResolveSecret scoped to one access target: the
// secret is only handed out when the CI is bound to targetKey through a
// cmdb_link of kind access_target. A target therefore cannot read the secrets
// of an unrelated CI even if it learns the cmdb:// reference. Every successful
// resolve appends a secret_used event carrying metadata only.
func (s *Service) ResolveSecretForTarget(ctx context.Context, ciKey, name, targetKey string) (string, error) {
	if err := validateKey(ciKey); err != nil {
		return "", err
	}
	if targetKey == "" {
		return "", fmt.Errorf("%w: 缺少 access target", ErrSecretUnavailable)
	}
	links, err := s.st.ListLinks(ctx, ciKey, RefAccessTarget, targetKey, 1)
	if err != nil {
		return "", err
	}
	if len(links) == 0 {
		return "", fmt.Errorf("%w: %s 未与 access target %s 绑定", ErrSecretUnavailable, ciKey, targetKey)
	}
	row, value, err := s.resolveSealed(ctx, ciKey, name)
	if err != nil {
		return "", err
	}
	s.appendEvent(ctx, Event{CIKey: ciKey, Kind: EventSecretUsed, Actor: ActorUnattributed, Detail: map[string]any{
		"name": name, "kind": row.Kind, "fingerprint": row.Fingerprint, "rev": row.Rev, "target": targetKey,
	}, At: s.now()})
	return value, nil
}

// ResolveSecretForFeature resolves a secret for a gateway feature that the
// operator pointed at it explicitly in gateway config (currently the Bailian
// usage credential via gateway.bailian_usage_secret_ref). Unlike
// ResolveSecretForTarget there is no cmdb_link binding: the authorization is
// the operator-owned config reference itself. The feature name is required so
// the audit trail stays explicit; every successful resolve appends a
// metadata-only secret_used event with target "gateway:<feature>".
func (s *Service) ResolveSecretForFeature(ctx context.Context, ciKey, name, feature string) (string, error) {
	if err := validateKey(ciKey); err != nil {
		return "", err
	}
	feature = strings.TrimSpace(feature)
	if feature == "" {
		return "", fmt.Errorf("%w: 缺少 gateway 用途标识", ErrSecretUnavailable)
	}
	row, value, err := s.resolveSealed(ctx, ciKey, name)
	if err != nil {
		return "", err
	}
	s.appendEvent(ctx, Event{CIKey: ciKey, Kind: EventSecretUsed, Actor: ActorUnattributed, Detail: map[string]any{
		"name": name, "kind": row.Kind, "fingerprint": row.Fingerprint, "rev": row.Rev, "target": "gateway:" + feature,
	}, At: s.now()})
	return value, nil
}

func (s *Service) resolveSealed(ctx context.Context, ciKey, name string) (secretRow, string, error) {
	if err := validateKey(ciKey); err != nil {
		return secretRow{}, "", err
	}
	if err := validateSecretName(name); err != nil {
		return secretRow{}, "", err
	}
	if len(s.opts.SecretKey) == 0 {
		return secretRow{}, "", fmt.Errorf("%w: 未配置主密钥（access master key）", ErrSecretUnavailable)
	}
	row, err := s.st.GetSecretSealed(ctx, ciKey, name)
	if err != nil {
		return secretRow{}, "", err
	}
	value, err := openSecretValue(s.opts.SecretKey, ciKey, name, row.Sealed)
	if err != nil {
		return secretRow{}, "", err
	}
	return row, value, nil
}
