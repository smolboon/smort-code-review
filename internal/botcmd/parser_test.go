// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package botcmd

import (
	"strings"
	"testing"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
)

func TestParseCommandsAndChatFallback(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantOK   bool
		wantKind Kind
		wantArgs string
	}{
		{"review", "@smort review", true, CmdReview, ""},
		{"full_review", "@smort full review", true, CmdFullReview, ""},
		{"alias_handle", "@smort-review: summary", true, CmdSummary, ""},
		{"pause", "@smort pause", true, CmdPause, ""},
		{"resume", "@smort resume", true, CmdResume, ""},
		{"resolve", "@smort resolve", true, CmdResolve, ""},
		{"diagram", "@smort generate sequence diagram", true, CmdGenerateDiagram, ""},
		{"docstrings", "@smort generate docstrings", true, CmdGenerateDocstrings, ""},
		{"unit_tests", "@smort generate unit tests", true, CmdGenerateUnitTests, ""},
		{"configuration", "@smort configuration", true, CmdConfiguration, ""},
		{"describe", "@smort describe", true, CmdDescribe, ""},
		{"describe_with_args", "@smort describe focus on API changes", true, CmdDescribe, "focus on API changes"},
		{"generate_description", "@smort generate description", true, CmdDescribe, ""},
		{"generate_description_alias", "@smort-review: GENERATE DESCRIPTION for release notes", true, CmdDescribe, "for release notes"},
		{"remember", "@smort remember Always use sync.Pool for byte buffers in parser", true, CmdRemember, "Always use sync.Pool for byte buffers in parser"},
		{"help_explicit", "@smort help", true, CmdHelp, ""},
		{"bare_mention_help", "@smort", true, CmdHelp, ""},
		{"chat_question", "@smort why did you flag this lock order?", true, CmdChat, "why did you flag this lock order?"},
		{"ignore_email", "Contact user@smort.dev for access", false, CmdNone, ""},
		{"ignore_code_fence", "```markdown\n@smort review\n```\nNormal text", false, CmdNone, ""},
		{"ignore_tilde_fence", "~~~\n@smort describe\n~~~\nNormal text", false, CmdNone, ""},
		{"ignore_blockquote", "> @smort full review\nThanks!", false, CmdNone, ""},
		{"after_fence_matches", "```text\n@smort pause\n```\n@smort resume", true, CmdResume, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Parse(tc.body)
			if ok != tc.wantOK {
				t.Fatalf("Parse(%q) ok = %v, want %v (got=%+v)", tc.body, ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.Arguments != tc.wantArgs {
				t.Errorf("Arguments = %q, want %q", got.Arguments, tc.wantArgs)
			}
		})
	}
}

func TestDetectFinishingTouchTriggersAndRenderers(t *testing.T) {
	before := "- [ ] Generate docstrings (`@smort generate docstrings`)\n- [ ] Generate unit tests (`@smort generate unit tests`)"
	after := "- [x] Generate docstrings (`@smort generate docstrings`)\n- [ ] Generate unit tests (`@smort generate unit tests`)"

	got := DetectFinishingTouchTriggers(before, after)
	if len(got) != 1 || got[0] != CmdGenerateDocstrings {
		t.Fatalf("DetectFinishingTouchTriggers = %v, want [generate_docstrings]", got)
	}
	// Already checked box does not re-trigger.
	if again := DetectFinishingTouchTriggers(after, after); len(again) != 0 {
		t.Fatalf("expected no re-trigger, got %v", again)
	}

	help := HelpMarkdown()
	if !strings.Contains(help, "@smort full review") || !strings.Contains(help, "@smort remember") || !strings.Contains(help, "@smort describe") {
		t.Errorf("unexpected HelpMarkdown:\n%s", help)
	}

	cfgMD := ConfigurationMarkdown(smortyaml.Default())
	if !strings.Contains(cfgMD, "assertive") || !strings.Contains(cfgMD, smortyaml.SchemaURL) {
		t.Errorf("unexpected ConfigurationMarkdown:\n%s", cfgMD)
	}
	if nilCfgMD := ConfigurationMarkdown(nil); !strings.Contains(nilCfgMD, "assertive") {
		t.Errorf("unexpected nil ConfigurationMarkdown:\n%s", nilCfgMD)
	}
}
