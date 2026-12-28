// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package smortyaml

import "strings"

const chillProfileGuidance = `#### Review Profile: Chill
- Prioritize high-signal issues: correctness bugs, security vulnerabilities, data loss, race conditions, resource leaks, and broken API or behavioral contracts.
- Suppress minor style preferences, cosmetic renames, subjective formatting opinions, and speculative micro-optimizations.
- Only raise a finding when you can point to a concrete failure mode or clear maintainability hazard.`

const assertiveProfileGuidance = `#### Review Profile: Assertive
- Perform a thorough review covering correctness, security, edge cases, error handling, concurrency, test coverage on critical paths, and maintainability.
- Report minor clarity, ergonomics, or cleanup issues as "low" severity nitpicks rather than inflating their severity.`

const aiSlopDetectionGuidance = `#### AI-Generated Code Quality Checks
- Flag redundant single-use wrappers, trivial pass-through helpers, or over-abstracted indirection that obscures control flow.
- Flag dead defensive branches, unreachable fallbacks, or impossible nil/type checks that contradict prior guards or static types.
- Flag duplicated helpers that re-implement existing utilities already present in the codebase.
- Flag swallowed errors (e.g. ignored error returns, empty catch blocks) and speculative unused parameters or dead feature flags.
- Flag misleading or stale comments/docstrings that contradict the implementation, while ignoring harmless brief comments.`

// ProfileInstructions builds the deterministic prompt instructions for the
// configured review profile, AI-slop detection toggle, and custom tone guidance.
func ProfileInstructions(profile string, aiSlopDetection bool, toneInstructions string) string {
	var sections []string

	switch strings.ToLower(strings.TrimSpace(profile)) {
	case ProfileChill:
		sections = append(sections, chillProfileGuidance)
	case ProfileAssertive:
		sections = append(sections, assertiveProfileGuidance)
	}

	if aiSlopDetection {
		sections = append(sections, aiSlopDetectionGuidance)
	}

	if tone := strings.TrimSpace(toneInstructions); tone != "" {
		sections = append(sections, "#### Tone Instructions\n"+tone)
	}

	return strings.Join(sections, "\n\n")
}
