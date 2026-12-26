// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package rules

import "github.com/eomecon/silphium/internal/ocr/gitcmd"

// WithWorkspaceSnapshot binds the resolver to a captured workspace snapshot so
// content sniffing reads from the snapshot rather than the live working tree.
func (c *composedResolver) WithWorkspaceSnapshot(head string, runner *gitcmd.Runner) LoadedResolver {
	system := *c.system
	system.ref, system.runner = head, runner
	bound := *c
	bound.system = &system
	return &bound
}
