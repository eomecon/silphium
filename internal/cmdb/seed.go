package cmdb

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// seedProposal is one target mapped onto a CI (plus its link).
type seedProposal struct {
	Target TargetInfo
	CIKey  string
	CIType string
	CI     CI
}

const maxDerivedKeyLen = 64

// proposeSeed maps access targets onto CIs, deterministically (targets sorted
// by key). Unsupported target kinds and over-long derived keys are reported in
// skipped with a stable reason.
func proposeSeed(targets []TargetInfo) ([]seedProposal, []string) {
	sorted := make([]TargetInfo, len(targets))
	copy(sorted, targets)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })

	proposals := make([]seedProposal, 0, len(sorted))
	skipped := make([]string, 0)
	for _, t := range sorted {
		if t.Labels["cmdb_derived"] == "1" {
			// Targets derived from a CMDB database CI must not be seeded back
			// as a second CMDB CI.
			skipped = append(skipped, t.Key+": derived from cmdb")
			continue
		}
		var ciType, prefix string
		switch t.Kind {
		case "ssh":
			ciType, prefix = TypeHost, "host:"
		case "db":
			ciType, prefix = TypeDatabase, "db:"
		case "k8s":
			ciType, prefix = TypeKubeCluster, "k8s:"
		default:
			skipped = append(skipped, t.Key+": unknown target kind")
			continue
		}
		key := prefix + t.Key
		if len(key) > maxDerivedKeyLen {
			skipped = append(skipped, t.Key+": derived key too long")
			continue
		}
		if err := validateKey(key); err != nil {
			skipped = append(skipped, t.Key+": invalid derived key")
			continue
		}
		attrs := seedAttrs(t, ciType)
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = t.Key
		}
		ci := CI{
			Key: key, Type: ciType, Name: name, Project: t.Project, Env: t.Env,
			Labels: map[string]string{}, Attrs: attrs, Source: SourceImported,
		}
		// Reuse the CreateCI normalisation; a long target name is rejected
		// here rather than at apply time. Source stays imported for seeded rows.
		if err := validateCI(&ci); err != nil {
			skipped = append(skipped, t.Key+": "+err.Error())
			continue
		}
		ci.Source = SourceImported
		proposals = append(proposals, seedProposal{Target: t, CIKey: key, CIType: ciType, CI: ci})
	}
	return proposals, skipped
}

func seedAttrs(t TargetInfo, ciType string) map[string]any {
	attrs := map[string]any{}
	switch ciType {
	case TypeHost:
		if t.Address != "" {
			attrs["address"] = t.Address
		}
		if t.Port != 0 {
			attrs["port"] = t.Port
		}
	case TypeDatabase:
		if t.Engine != "" {
			attrs["engine"] = t.Engine
		}
		if t.Database != "" {
			attrs["database"] = t.Database
		}
		if t.Address != "" {
			attrs["address"] = t.Address
		}
		if t.Port != 0 {
			attrs["port"] = t.Port
		}
	case TypeKubeCluster:
		if t.KubeContext != "" {
			attrs["kube_context"] = t.KubeContext
		}
	}
	return attrs
}

// Seed backfills host / database / kube_cluster CIs from access targets and
// binds them. Dry-run (apply == false) writes nothing. Apply is idempotent:
// existing CIs are never modified and existing links are never duplicated.
func (s *Service) Seed(ctx context.Context, actor string, apply bool) (SeedResult, error) {
	if s.opts.Targets == nil {
		return SeedResult{}, fmt.Errorf("%w: access 未启用，无法回填", ErrValidation)
	}
	targets, err := s.opts.Targets.ListTargets(ctx)
	if err != nil {
		return SeedResult{}, err
	}
	proposals, skipped := proposeSeed(targets)
	res := SeedResult{Applied: apply, Proposed: make([]SeedProposal, 0, len(proposals)), Skipped: skipped}
	for _, p := range proposals {
		_, ciErr := s.st.GetCI(ctx, p.CIKey)
		existingCI := ciErr == nil
		if ciErr != nil && !isNotFound(ciErr) {
			return SeedResult{}, ciErr
		}
		_, existingLink, linkErr := s.st.LinkExists(ctx, RefAccessTarget, p.Target.Key)
		if linkErr != nil {
			return SeedResult{}, linkErr
		}
		res.Proposed = append(res.Proposed, SeedProposal{
			TargetKey: p.Target.Key, CIKey: p.CIKey, Type: p.CIType,
			ExistingCI: existingCI, ExistingLink: existingLink,
		})
	}
	if !apply {
		return res, nil
	}
	now := s.now()
	actor = actorOr(actor)
	for i, p := range proposals {
		prop := res.Proposed[i]
		ci := p.CI
		ci.CreatedAt, ci.UpdatedAt = now, now
		ci.CreatedBy, ci.UpdatedBy = actor, actor
		_, created, err := s.st.InsertImportedCI(ctx, ci)
		if err != nil {
			return res, err
		}
		if created {
			res.CreatedCIs++
			s.appendEvent(ctx, Event{
				CIKey: ci.Key, Kind: EventCICreated, Actor: actor,
				Detail: map[string]any{"type": ci.Type, "source": SourceImported, "rev": 1}, At: now,
			})
		} else {
			res.SkippedCount++
		}
		if prop.ExistingLink {
			continue
		}
		link := Link{
			CIKey: ci.Key, RefKind: RefAccessTarget, RefKey: p.Target.Key, Role: "access",
			Source: SourceImported, CreatedAt: now, CreatedBy: actor,
		}
		if _, err := s.st.CreateLink(ctx, link); err != nil {
			if isConflict(err) {
				res.SkippedCount++
				continue
			}
			return res, err
		}
		res.CreatedLinks++
		s.appendEvent(ctx, Event{
			CIKey: ci.Key, Kind: EventLinkAdded, Actor: actor,
			Detail: map[string]any{"ref_kind": RefAccessTarget, "ref_key": p.Target.Key, "role": "access"}, At: now,
		})
	}
	return res, nil
}
