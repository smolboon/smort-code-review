// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/smolboon/smort-code-review/internal/agent"
	"github.com/smolboon/smort-code-review/internal/analyzers"
	"github.com/smolboon/smort-code-review/internal/config/guidelines"
	"github.com/smolboon/smort-code-review/internal/config/rules"
	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/config/toolsconfig"
	"github.com/smolboon/smort-code-review/internal/diff"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/mcp"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
	"github.com/smolboon/smort-code-review/internal/sarif"
	"github.com/smolboon/smort-code-review/internal/session"
	"github.com/smolboon/smort-code-review/internal/telemetry"
	"github.com/smolboon/smort-code-review/internal/tool"
	"github.com/smolboon/smort-code-review/internal/workflow"
	"github.com/spf13/cobra"

	"go.opentelemetry.io/otel/codes"
)

type reviewOptions struct {
	rulePath                string
	repoDir                 string
	from                    string
	to                      string
	commit                  string
	resume                  string
	liveWorkspaceParent     bool
	excludes                string
	outputFormat            string
	audience                string
	outputPath              string
	background              string
	backgroundFile          string
	provider                string
	model                   string
	concurrency             int
	concurrentTaskTimeout   int
	maxTools                int
	maxGitProcs             int
	maxTokens               int
	maxTokensBudget         int
	effort                  string
	profile                 string
	noAnalyzers             bool
	plain                   bool
	promptOnly              bool
	sarif                   bool
	sarifOut                string
	plan                    bool
	noFilter                bool
	preview                 bool
	analysis                bool
	analysisMaxTokensBudget int
}

var reviewOpts reviewOptions

var reviewCmd = &cobra.Command{
	Use:     "review [flags]",
	Aliases: []string{"r"},
	Short:   "Start a diff-based code review",
	Long:    "Start a diff-based code review using a configurable LLM. Workspace reviews capture changes once at startup. Later edits are not included; if capture fails, the review does not start.",
	Args:    cobra.NoArgs,
	Example: `  # Review staged + unstaged + untracked changes in current workspace
  smort review

  # Review a branch against its base (merge-base mode)
  smort review --from master --to dev-ref

  # Review the current branch against main (--to defaults to HEAD)
  smort review --from main

  # Review a specific commit
  smort review --commit abc123
  smort review -c abc123

  # Review with peer Behavior/Impact and maintainer decision reports
  smort review --analysis
  smort review --commit HEAD --analysis
  smort review --from master --to dev-ref --analysis --format json

  # Resume a previous range review
  smort review --from master --to dev-ref --resume <session-id>

  # Output JSON format
  smort review --format json
  smort review -f json

  # Select a configured provider and model for this run only
  smort review --provider anthropic --model claude-opus-4-6 --format json

  # Agent mode (summary only, no progress lines)
  smort review --audience agent

  # Preview which files will be reviewed
  smort review --preview
  smort review -c abc123 -p

  # Exclude generated files / fixtures
  smort review --exclude '**/generated/*,**/testdata/*'

  # Provide requirement/business context inline or from a Markdown file
  smort review --background "Adding rate limiting to the login API"
  smort review --background-file ./docs/requirements.md`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateReviewOptions(&reviewOpts); err != nil {
			return err
		}
		// First signal cancels the context so the defer chain shuts down
		// gracefully; a second signal force-exits instead of being dropped
		// for the whole shutdown window (see interrupt.go).
		ctx, stop := interruptContextWithForcedExit(cmd.Context())
		defer stop()
		return executeReviewContext(ctx, reviewOpts)
	},
}

func init() {
	registerReviewFlags(reviewCmd, &reviewOpts)
}

func executeReviewContext(ctx context.Context, opts reviewOptions) (retErr error) {
	out, closeOut, err := resolveOutputWriter(opts.outputPath, opts.outputFormat)
	if err != nil {
		return err
	}
	if sarifPath := strings.TrimSpace(opts.sarifOut); sarifPath != "" {
		if st, statErr := os.Stat(sarifPath); statErr == nil && st.IsDir() {
			return fmt.Errorf("--sarif-out %q is a directory", sarifPath)
		}
	}
	closeOutPending := true
	finishOutput := func() error {
		if !closeOutPending {
			return nil
		}
		closeOutPending = false
		if cerr := closeOut(); cerr != nil {
			return fmt.Errorf("close output file: %w", cerr)
		}
		return nil
	}
	defer func() {
		if cerr := finishOutput(); cerr != nil {
			retErr = errors.Join(retErr, cerr)
		}
	}()

	contentRef, _ := tool.ParseReviewMode(opts.from, opts.to, opts.commit).RefValue(opts.to, opts.commit)
	cc, err := loadContextWithRuleOptions(opts.repoDir, opts.rulePath, rules.ResolverOptions{Ref: contentRef, StrictProjectRules: contentRef == ""}, 0, opts.maxGitProcs, true)
	if err != nil {
		return err
	}
	cc.Template.MaxToolRequestTimes = resolveMaxTools(cc.Template.MaxToolRequestTimes, opts.maxTools)
	if !opts.plan {
		cc.Template.PlanTask = nil
	}
	applyCLIExcludes(cc, splitPaths(opts.excludes))

	// Reject option injection before the first Git invocation.
	if err := validateReviewRefs(cc.RepoDir, opts); err != nil {
		return err
	}

	bg, err := resolveBackground(cc.RepoDir, opts.background, opts.backgroundFile, opts.commit)
	if err != nil {
		return err
	}
	opts.background = bg

	if opts.preview {
		return runPreviewContext(ctx, cc, opts, out)
	}

	resumeState, err := loadReviewResumeState(cc.RepoDir, opts)
	if err != nil {
		return err
	}
	opts.liveWorkspaceParent = resumeState != nil && resumeState.Manifest != nil && !resumeState.Manifest.Input.WorkspaceSnapshot

	mainToolDefs, err := loadToolDefs(cc.Template.MainTask.Tools)
	if err != nil {
		return fmt.Errorf("MAIN_TASK.tools: %w", err)
	}
	var planToolDefs []llm.ToolDef
	if plan := cc.Template.PlanTask; plan != nil {
		planToolDefs, err = loadToolDefs(plan.ToolReferences)
		if err != nil {
			return fmt.Errorf("PLAN_TASK.tool_references: %w", err)
		}
	}
	rt, err := loadLLMRuntime(cc.Template, llm.ResolveOptions{
		Provider: opts.provider,
		Model:    opts.model,
		Context:  ctx,
	})
	if err != nil {
		return err
	}
	maxTokens, err := resolveMaxTokens(cc.Template.MaxTokens, rt.AppCfg, opts.maxTokens)
	if err != nil {
		return err
	}
	cc.Template.MaxTokens = maxTokens

	repoYAML, _, err := smortyaml.LoadRepo(cc.RepoDir, contentRef == "")
	if err != nil {
		return fmt.Errorf("load .smort.yaml: %w", err)
	}
	if opts.effort == "" && repoYAML != nil && repoYAML.Reviews.Effort != "" {
		opts.effort = repoYAML.Reviews.Effort
	}
	if opts.maxTokensBudget == 0 && repoYAML != nil && repoYAML.Reviews.MaxTokensBudget > 0 {
		opts.maxTokensBudget = repoYAML.Reviews.MaxTokensBudget
	}

	effort, err := resolveEffort(rt.AppCfg, opts.effort)
	if err != nil {
		return err
	}
	cc.Template.ApplyEffort(effort)

	reviewProfile := opts.profile
	aiSlopDetection := false
	toneInstructions := ""
	if repoYAML != nil {
		if reviewProfile == "" && repoYAML.Reviews.Profile != "" {
			reviewProfile = repoYAML.EffectiveProfile()
		}
		aiSlopDetection = repoYAML.EffectiveAISlopDetection()
		toneInstructions = repoYAML.ToneInstructions
	}

	guideOpts := guidelines.Options{
		Enabled:    true,
		AutoDetect: true,
		Ref:        contentRef,
		Runner:     cc.GitRunner,
	}
	if repoYAML != nil {
		guideOpts.Enabled = repoYAML.EffectiveCodeGuidelinesEnabled()
		guideOpts.AutoDetect = repoYAML.EffectiveCodeGuidelinesAutoDetect()
		guideOpts.FilePatterns = repoYAML.KnowledgeBase.CodeGuidelines.FilePatterns
	}
	var guidelineSet *guidelines.Set
	if gs, gErr := guidelines.Discover(cc.RepoDir, guideOpts); gErr != nil {
		fmt.Fprintf(os.Stderr, "[smort] warning: load coding guidelines: %v\n", gErr)
	} else {
		guidelineSet = gs
	}

	var analyzerRunner *analyzers.Runner
	var analyzerConfig smortyaml.ToolsConfig
	if !opts.noAnalyzers && repoYAML != nil && (contentRef == "" || contentRef == "HEAD") {
		analyzerRunner = analyzers.NewDefaultRunner()
		analyzerConfig = repoYAML.Reviews.Tools
	}

	var learningsStore *knowledge.Store
	learningsOptOut := repoYAML != nil && repoYAML.KnowledgeBase.OptOut != nil && *repoYAML.KnowledgeBase.OptOut
	if !learningsOptOut {
		if ls, lErr := knowledge.OpenDefault(); lErr == nil {
			learningsStore = ls
		}
	}

	llmIdentity := &jsonLLMIdentity{
		Provider: rt.Provider,
		Model:    rt.Model,
	}

	codeTools, err := prepareReviewCodeTools(ctx, cc, opts, nil)
	if err != nil {
		return fmt.Errorf("prepare code tools: %w", err)
	}
	snapshot := codeTools.snapshot
	if snapshot != nil {
		defer func() { retErr = errors.Join(retErr, snapshot.Close()) }()
	}
	if err := validateResumeIdentity(ctx, cc, opts, rt, resumeState, codeTools); err != nil {
		return err
	}
	withSides := toolsconfig.WithComparisonSides
	if snapshot != nil {
		withSides = toolsconfig.WithSnapshotSides
	}
	mainToolDefs, err = withSides(mainToolDefs)
	if err != nil {
		return err
	}
	planToolDefs, err = withSides(planToolDefs)
	if err != nil {
		return err
	}
	tools := buildToolRegistryWithCodeAccess(rt.Collector, codeTools.reader, codeTools.access)

	var mcpClients []*mcp.Client
	if snapshot == nil {
		mcpClients = initMCPClients(ctx, rt.AppCfg, tools, cc.RepoDir, Version)
	} else if rt.AppCfg != nil && len(rt.AppCfg.MCPServers) != 0 {
		fmt.Fprintln(os.Stderr, "[smort] MCP tools are unavailable for workspace snapshots: their reads cannot be pinned to the captured revision.")
	}
	defer closeReviewMCPClients(mcpClients)

	mcpToolDefs := mcp.CollectToolDefs(mcpClients, tools)
	planToolDefs = append(planToolDefs, mcpToolDefs...)
	mainToolDefs = append(mainToolDefs, mcpToolDefs...)

	ag := agent.New(agent.Args{
		AnalysisEnabled:       opts.analysis,
		RepoDir:               cc.RepoDir,
		From:                  opts.from,
		To:                    opts.to,
		Commit:                opts.commit,
		ReviewMode:            reviewModeFromOptions(opts),
		Template:              *cc.Template,
		SystemRule:            cc.Resolver,
		FileFilter:            cc.FileFilter,
		LLMClient:             rt.Client,
		RetryCollector:        rt.RetryCollector,
		Tools:                 tools,
		PlanToolDefs:          planToolDefs,
		MainToolDefs:          mainToolDefs,
		CommentCollector:      rt.Collector,
		CommentWorkerPool:     agent.NewCommentWorkerPool(opts.concurrency),
		MaxConcurrency:        opts.concurrency,
		ConcurrentTaskTimeout: opts.concurrentTaskTimeout,
		Model:                 rt.Model,
		Provider:              rt.Provider,
		EndpointSource:        rt.Source,
		Background:            opts.background,
		GitRunner:             cc.GitRunner,
		Resume:                resumeState,
		SealedInput:           codeTools.resolution,
		WorkspaceSnapshot:     snapshot,
		MaxTokensBudget:       int64(opts.maxTokensBudget),
		SkipFilter:            opts.noFilter,
		RuntimeConfig:         rt.RuntimeConfig,
		ReviewProfile:         reviewProfile,
		AISlopDetection:       aiSlopDetection,
		ToneInstructions:      toneInstructions,
		Guidelines:            guidelineSet,
		AnalyzerRunner:        analyzerRunner,
		AnalyzerConfig:        analyzerConfig,
		Learnings:             learningsStore,
	})

	closeRaw := bindRawWriter(rt.RawHolder, cc.RepoDir, ag.Session())
	defer closeRaw()

	// Silence progress output during execution; restored before the trace
	// summary in agent-text mode (and on function exit otherwise).
	q := newQuietHandle(opts.outputFormat, opts.audience)
	defer q.Restore()

	runCtx, span := telemetry.StartSpan(telemetry.ContextWithTraceParentFromEnv(ctx), "review.run")
	defer span.End()
	telemetry.SetAttr(span, "review.repo", cc.RepoDir)
	telemetry.SetAttr(span, "review.from", opts.from)
	telemetry.SetAttr(span, "review.to", opts.to)
	telemetry.SetAttr(span, "review.model", rt.Model)
	var traceID string
	if telemetry.IsEnabled() {
		traceID = telemetry.TraceIDFromContext(ctx)
		if !isMachineReadable(opts.outputFormat) {
			fmt.Fprintf(os.Stderr, "[smort] TraceID: %s\n", traceID)
		}
	}
	startTime := time.Now()

	var resultProvider ResultProvider = ag
	var comments []model.LlmComment
	var runErr error
	if opts.analysis {
		request := analysisInputForReview(cc, opts, rt, ag.Session().SessionID, *codeTools.resolution)
		request.input.Snapshot = snapshot
		execution := newAnalysisExecution(request)
		outcome := workflow.Run(runCtx, ag.Run, execution.run)
		comments, runErr = outcome.Comments, outcome.ReviewError
		report := execution.report(outcome.Analysis, outcome.AnalysisError)
		resultProvider = &combinedResult{Agent: ag, report: report, reviewErr: runErr, reviewElapsed: outcome.ReviewElapsed}
		if report.Status != "completed" {
			fmt.Fprintf(os.Stderr, "[smort] warning: analysis execution %s; see the Analysis diagnostics in the result\n", report.Status)
		}
	} else {
		comments, runErr = ag.Run(runCtx)
	}
	manifest := ag.RunManifest()

	// The agent already froze an equal snapshot before session_end was written.
	// Freeze is a deterministic read over the collector, so taking the CLI's own
	// snapshot here preserves the existing output path without exposing agent
	// state solely for reuse.
	retryReport, freezeErr := rt.RetryCollector.Freeze(ag.Session().SessionID)
	if freezeErr != nil {
		// A construction error means the collector's invariants were violated, so
		// the report is self-contradictory and must not be published at all
		// (Freeze already returned nil). Retry reporting is observability only, so
		// its invariant failure must not change the review's exit status.
		fmt.Fprintf(os.Stderr, "[smort] warning: freeze retry report: %v (retry report suppressed)\n", freezeErr)
	}

	resultErr := reviewResultError(runErr, manifest)
	if opts.analysis && resultErr == nil {
		resultErr = ctx.Err()
	}
	if resultErr != nil {
		span.SetStatus(codes.Error, resultErr.Error())
		span.RecordError(resultErr)
	}

	// A successfully constructed manifest is publishable even when execution or
	// session delivery failed. Emit it first, then return the independent process
	// error so JSON consumers retain the complete coverage diagnosis.
	var emitErr error
	emitted := manifest != nil || runErr == nil || opts.analysis
	if emitted {
		var resolvedComments []model.LlmComment
		resolved := false
		resolveOnce := func() []model.LlmComment {
			if !resolved {
				resolvedComments = inCommentSeverityOrder(comments, diff.ResolveLineNumbers(comments, resultProvider.Diffs()))
				resolved = true
			}
			return resolvedComments
		}
		switch {
		case opts.promptOnly:
			q.Restore()
			emitPromptOnlyComments(resolveOnce(), out)
			emitErr = writeOutError(out)
		case opts.plain:
			q.Restore()
			emitPlainComments(resolveOnce(), out)
			emitErr = writeOutError(out)
		case opts.sarif:
			emitErr = emitSARIFComments(resolveOnce(), Version, out)
		default:
			emitErr = emitRunResult(runCtx, resultProvider, comments, startTime, opts.outputFormat, opts.audience, q, llmIdentity, out, retryReport)
		}
		if emitErr != nil {
			emitErr = fmt.Errorf("emit review result: %w", emitErr)
		} else {
			// Commit the report before potentially slow MCP shutdown. The deferred
			// close remains a fallback for every earlier return and emit failure.
			emitErr = finishOutput()
		}
		if sarifPath := strings.TrimSpace(opts.sarifOut); sarifPath != "" {
			if sErr := writeSARIFFile(sarifPath, resolveOnce(), Version); sErr != nil {
				emitErr = errors.Join(emitErr, fmt.Errorf("write sarif output: %w", sErr))
			}
		}
	}
	if resultErr != nil {
		q.Restore()
		// The report has exactly one exit per run. emitRunResult already published
		// it whenever it ran (which it does even for a fully failed run, since a
		// failed manifest is still publishable), so the failure-usage path gets it
		// only when that call was skipped entirely.
		failureReport := retryReport
		if emitted {
			failureReport = nil
		}
		emitFailureUsage(resultProvider, reviewDuration(resultProvider, startTime), opts.outputFormat, llmIdentity, failureReport)
		if id := ag.SessionID(); id != "" {
			if opts.analysis {
				fmt.Fprintf(os.Stderr, "[smort] Review session: %s (--analysis requires a fresh run)\n", id)
			} else {
				fmt.Fprintf(os.Stderr, "[smort] Session: %s (retry with: --resume %s)\n", id, id)
			}
		}
		return errors.Join(resultErr, emitErr)
	}
	return emitErr
}

func emitPlainComments(comments []model.LlmComment, out io.Writer) {
	if len(comments) == 0 {
		fmt.Fprintln(out, "No issues found.")
		return
	}
	for _, c := range comments {
		loc := c.Path
		if c.StartLine > 0 {
			if c.EndLine > c.StartLine {
				loc = fmt.Sprintf("%s:%d-%d", c.Path, c.StartLine, c.EndLine)
			} else {
				loc = fmt.Sprintf("%s:%d", c.Path, c.StartLine)
			}
		}
		sev := c.Severity
		if sev == "" {
			sev = "medium"
		}
		cat := c.Category
		if cat == "" {
			cat = "other"
		}
		line := strings.ReplaceAll(strings.TrimSpace(c.Content), "\n", " ")
		fmt.Fprintf(out, "%s [%s/%s] %s\n", loc, sev, cat, line)
	}
}

func emitPromptOnlyComments(comments []model.LlmComment, out io.Writer) {
	if len(comments) == 0 {
		fmt.Fprintln(out, "No issues found.")
		return
	}
	for i, c := range comments {
		if i > 0 {
			fmt.Fprintln(out, "\n---")
		}
		fmt.Fprintln(out, prrender.BuildAIAgentPrompt(c))
	}
}

func emitSARIFComments(comments []model.LlmComment, version string, out io.Writer) error {
	data, err := sarif.Marshal(comments, sarif.Options{ToolVersion: version})
	if err != nil {
		return fmt.Errorf("marshal sarif: %w", err)
	}
	if _, err := out.Write(data); err != nil {
		return err
	}
	return writeOutError(out)
}

func writeSARIFFile(path string, comments []model.LlmComment, version string) error {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		return fmt.Errorf("--sarif-out %q is a directory", path)
	}
	data, err := sarif.Marshal(comments, sarif.Options{ToolVersion: version})
	if err != nil {
		return fmt.Errorf("marshal sarif: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create sarif output directory %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write sarif file %s: %w", path, err)
	}
	fmt.Fprintf(os.Stderr, "[smort] SARIF report written to %s\n", path)
	return nil
}

// resolveMaxTools applies --max-tools as a cap rather than a floor: an
// explicit value wins over the template default in both directions. Shared
// by review and scan, which each own a template but take the same flag.
func resolveMaxTools(templateDefault, cliValue int) int {
	if cliValue > 0 {
		return cliValue
	}
	return templateDefault
}

func reviewResultError(runErr error, manifest *session.RunManifest) error {
	if runErr != nil {
		return fmt.Errorf("review failed: %w", runErr)
	}
	if reviewManifestRequiresNonZeroExit(manifest) {
		// Operational item failures make a partial review fail the process so CI
		// cannot mistake incomplete coverage for success. A controlled budget stop
		// remains the sole partial-success case; when every item failed, StateFailed
		// still exits non-zero regardless of classification. Partial and failed
		// results remain publishable because runReview emits the frozen manifest
		// before this error decides the process status.
		//
		// Reasons stored in the manifest already went through sanitizeReason, so
		// they are safe to echo on stderr.
		if rf := manifest.RunFailure; rf != nil {
			if rf.Reason != "" {
				return fmt.Errorf("review failed (%s): %s", rf.Classification, rf.Reason)
			}
			return fmt.Errorf("review failed (%s)", rf.Classification)
		}
		prefix := "review failed"
		if manifest.TerminalState == session.StatePartial {
			prefix = "review incomplete"
		}
		return fmt.Errorf("%s: %d of %d selected item(s) failed", prefix,
			len(manifest.Coverage.Failed), len(manifest.Coverage.Selected))
	}
	return nil
}

// reviewManifestRequiresNonZeroExit is the shared CLI/SARIF success policy.
// A partial review caused exclusively by declared budget limits keeps its
// historical successful exit, but timeout, provider, configuration, panic and
// unknown item failures are operational failures even when sibling items
// completed. A fully failed manifest always fails the process.
func reviewManifestRequiresNonZeroExit(manifest *session.RunManifest) bool {
	if manifest == nil {
		return false
	}
	if manifest.TerminalState == session.StateFailed {
		return true
	}
	if manifest.TerminalState != session.StatePartial {
		return false
	}
	for _, item := range manifest.Coverage.Failed {
		if item.Classification != session.FailureBudget {
			return true
		}
	}
	return false
}

func loadReviewResumeState(repoDir string, opts reviewOptions) (*session.ResumeState, error) {
	if opts.resume == "" {
		return nil, nil
	}
	current := session.SessionOptions{
		ReviewMode: reviewModeFromOptions(opts),
		DiffFrom:   opts.from,
		DiffTo:     opts.to,
		DiffCommit: opts.commit,
	}
	state, err := session.LoadReviewResumeState(repoDir, opts.resume)
	if err != nil {
		return nil, fmt.Errorf("load resume session: %w (run 'smort session list' to see available sessions)", err)
	}
	if err := state.ValidateOptions(current); err != nil {
		return nil, fmt.Errorf("%w (run 'smort session list' to see available sessions)", err)
	}
	// A parent whose every item failed is deliberately allowed through: it has a
	// verifiable manifest, so its whole selected set can simply be re-dispatched.
	// Whether the checkpoints may be reused at all is decided later, by
	// validateResumeIdentity, once the input identity is known.
	return state, nil
}

// validateResumeIdentity rejects a resume whose input, rules, provider or model
// no longer match the parent run.
//
// It must run before agent.New: agent.New creates the session, and session.New
// writes session_start immediately, so validating any later would leave an orphan
// session on disk behind every rejection. It must also run after max-tokens is
// resolved, because the selection's size gate measures each file's diff
// against that ceiling on its own — grouping never enters this decision — and
// what it drops is what the input identity stops covering.
//
// provider and model are explicit exactly when their flag was passed on this
// command line: both default to the empty string and nothing else can set them,
// so a provider that changed via config file or environment stays implicit —
// which is the transition this check exists to reject.
func validateResumeIdentity(ctx context.Context, cc *commonContext, opts reviewOptions, rt *llmRuntime, state *session.ResumeState, setup *reviewCodeTools) error {
	if state == nil {
		return nil
	}
	args := agent.Args{
		RepoDir:    cc.RepoDir,
		From:       opts.from,
		To:         opts.to,
		Commit:     opts.commit,
		ReviewMode: reviewModeFromOptions(opts),
		Template:   *cc.Template,
		SystemRule: cc.Resolver,
		FileFilter: cc.FileFilter,
		GitRunner:  cc.GitRunner,
	}
	if setup != nil {
		args.SealedInput, args.WorkspaceSnapshot = setup.resolution, setup.snapshot
	}
	sealed, err := agent.ResolveIdentity(ctx, args)
	if err != nil {
		return fmt.Errorf("resolve current input identity: %w", err)
	}
	if args.WorkspaceSnapshot != nil && state.Manifest != nil && state.Manifest.Input.WorkspaceSnapshot && state.Manifest.Input.SourceArtifactSHA256 != sealed.Identity.SourceArtifactSHA256 {
		args.WorkspaceSnapshot.UseHistoricalSnapshotParent()
		sealed, err = agent.ResolveIdentity(ctx, args)
		if err != nil {
			return fmt.Errorf("resolve original workspace patch identity: %w", err)
		}
	}
	return state.ValidateResume(session.ResumeRequest{
		Identity:         sealed.Identity,
		Provider:         rt.Provider,
		Model:            rt.Model,
		ProviderExplicit: opts.provider != "",
		ModelExplicit:    opts.model != "",
	})
}

// fileReadRef picks the ref file_read resolves paths against.
//
// A sealed input replaces the ref the user typed with the commit that ref
// resolved to at admission. The diff under review is pinned to that same commit,
// so leaving the reader on a moving ref would let the model read one version of a
// file while reviewing the diff of another. Workspace mode has no ref at all, and
// keeps none: its content is the working tree, which is what the diff describes.
func fileReadRef(mode tool.ReviewMode, opts reviewOptions, sealed *diff.InputResolution) string {
	ref, ok := mode.RefValue(opts.to, opts.commit)
	if !ok {
		return ""
	}
	if sealed != nil && sealed.ResolvedHead != "" {
		return sealed.ResolvedHead
	}
	return ref
}

func reviewModeFromOptions(opts reviewOptions) string {
	if opts.commit != "" {
		return session.ReviewModeCommit
	}
	if opts.from != "" && opts.to != "" {
		return session.ReviewModeRange
	}
	return session.ReviewModeWorkspace
}

// resolveRepoDir resolves the project rule root for `smort rules check`.
// A failed Git probe may hide a worktree root, so surface the failure instead
// of silently loading rules from the requested subdirectory.
func resolveRepoDir(input string) (string, error) {
	absPath, err := absInputDir(input)
	if err != nil {
		return "", err
	}
	isGit, probeErr := probeGitDir(absPath)
	if probeErr != nil {
		return "", probeErr
	}
	if !isGit {
		return absPath, nil
	}
	return anchorToGitTopLevel(absPath)
}

// requireGitRepo validates that the given directory is part of a git repository.
func requireGitRepo(dir string) error {
	repoDir, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}
	out, err := runGitCmd(repoDir, "rev-parse", "--git-dir")
	if err != nil || len(out) == 0 {
		return fmt.Errorf("%s is not a git repository, code review requires a valid git repository", repoDir)
	}
	return nil
}

func validateReviewRefs(repoDir string, opts reviewOptions) error {
	refs := []struct {
		flag string
		ref  string
	}{
		{"--from", opts.from},
		{"--to", opts.to},
		{"--commit", opts.commit},
	}
	for _, item := range refs {
		if item.ref == "" {
			continue
		}
		if strings.HasPrefix(item.ref, "-") {
			return fmt.Errorf("%s value %q is not a valid git ref: refs must not start with '-'", item.flag, item.ref)
		}
		if out, err := runGitCmd(repoDir, "rev-parse", "--verify", "--end-of-options", item.ref+"^{commit}"); err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("%s value %q is not a valid commit ref: %s", item.flag, item.ref, msg)
			}
			return fmt.Errorf("%s value %q is not a valid commit ref", item.flag, item.ref)
		}
	}
	return nil
}

func runPreviewContext(ctx context.Context, cc *commonContext, opts reviewOptions, out io.Writer) (retErr error) {
	maxTokens, err := previewMaxTokens(cc.Template.MaxTokens, opts.maxTokens)
	if err != nil {
		return err
	}
	// A copy, so resolving the preview's limit cannot leak into the caller's
	// template. Selection reads MaxTokens and nothing else.
	tpl := *cc.Template
	tpl.MaxTokens = maxTokens

	var snapshot *diff.WorkspaceSnapshot
	if tool.ParseReviewMode(opts.from, opts.to, opts.commit) == tool.ModeWorkspace {
		base, err := diff.NewWorkspaceProvider(cc.RepoDir, cc.GitRunner).ResolveWorkspaceComparison(ctx)
		if err != nil {
			return err
		}
		captureCtx := ctx
		if opts.concurrentTaskTimeout > 0 {
			var cancel context.CancelFunc
			captureCtx, cancel = context.WithTimeout(ctx, time.Duration(opts.concurrentTaskTimeout)*time.Minute)
			defer cancel()
		}
		snapshot, err = diff.CaptureWorkspacePreview(captureCtx, cc.RepoDir, base, cc.GitRunner)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, snapshot.Close()) }()
	}
	preview, err := agent.Preview(ctx, agent.Args{
		WorkspaceSnapshot: snapshot,
		RepoDir:           cc.RepoDir,
		From:              opts.from,
		To:                opts.to,
		Commit:            opts.commit,
		Template:          tpl,
		FileFilter:        cc.FileFilter,
		GitRunner:         cc.GitRunner,
	})
	if err != nil {
		return fmt.Errorf("preview failed: %w", err)
	}

	return outputPreview(preview, opts.outputFormat, out)
}

func initMCPClients(ctx context.Context, cfg *Config, tools *tool.Registry, repoDir, version string) []*mcp.Client {
	if cfg == nil || len(cfg.MCPServers) == 0 {
		return nil
	}

	mcpNames := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		mcpNames = append(mcpNames, name)
	}
	sort.Strings(mcpNames)

	var clients []*mcp.Client
	for _, name := range mcpNames {
		serverCfg := cfg.MCPServers[name]

		isRemote := serverCfg.Type == "remote"

		if isRemote {
			if serverCfg.URL == "" {
				fmt.Fprintf(os.Stderr, "[smort] WARNING: remote MCP server %q has no URL configured, skipping\n", name)
				continue
			}
			initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
			mc, err := mcp.NewRemoteClient(initCtx, name, serverCfg.URL, serverCfg.Headers, version)
			initCancel()
			if err != nil {
				fmt.Fprintf(os.Stderr, "[smort] WARNING: failed to connect to remote MCP server %q: %v\n", name, err)
				continue
			}
			clients = append(clients, mc)
			mcp.RegisterAll(tools, mc, serverCfg.Tools)
			continue
		}

		if serverCfg.Command == "" {
			fmt.Fprintf(os.Stderr, "[smort] WARNING: MCP server %q has no command configured, skipping\n", name)
			continue
		}
		if serverCfg.Setup != "" {
			fmt.Fprintf(os.Stderr, "[smort] Running setup for MCP server %q: %s\n", name, serverCfg.Setup)
			setupCtx, setupCancel := context.WithTimeout(ctx, 5*time.Minute)
			setupCmd := shellCommand(setupCtx, serverCfg.Setup)
			setupCmd.Dir = repoDir
			configureProcessGroup(setupCmd)
			output, err := setupCmd.CombinedOutput()
			setupCancel()
			if err != nil {
				fmt.Fprintf(os.Stderr, "[smort] ERROR: MCP server %q setup command failed.\n", name)
				fmt.Fprintf(os.Stderr, "[smort]   Command: %s\n", serverCfg.Setup)
				fmt.Fprintf(os.Stderr, "[smort]   Working directory: %s\n", repoDir)
				fmt.Fprintf(os.Stderr, "[smort]   Error: %v\n", err)
				if len(output) > 0 {
					fmt.Fprintf(os.Stderr, "[smort]   Output:\n%s\n", string(output))
				}
				fmt.Fprintf(os.Stderr, "[smort]   Skipping MCP server %q — review will proceed without it.\n", name)
				continue
			}
		}

		initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
		mc, err := mcp.NewClient(initCtx, name, serverCfg.Command, serverCfg.Args, serverCfg.Env, repoDir, version)
		initCancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[smort] WARNING: failed to start MCP server %q: %v\n", name, err)
			continue
		}
		clients = append(clients, mc)
		mcp.RegisterAll(tools, mc, serverCfg.Tools)
	}
	return clients
}

// closeReviewMCPClients is a variable so tests can observe the shutdown
// boundary without starting an intentionally unresponsive subprocess.
var closeReviewMCPClients = func(clients []*mcp.Client) {
	closeCtx, cancel := context.WithTimeout(context.Background(), mcp.CloseAllTimeout)
	defer cancel()
	if err := mcp.CloseAll(closeCtx, clients); err != nil {
		fmt.Fprintf(os.Stderr, "[smort] WARNING: %v\n", err)
	}
}

func buildToolRegistry(collector *tool.CommentCollector, fr *tool.FileReader) *tool.Registry {
	return buildToolRegistryWithCodeAccess(collector, fr, nil)
}

func buildToolRegistryWithCodeAccess(collector *tool.CommentCollector, fr *tool.FileReader, access *tool.CodeAccess) *tool.Registry {
	reg := tool.NewRegistry()
	reader := tool.NewFileRead(fr)
	reader.Access = access
	finder := tool.NewFileFind(fr)
	finder.Access = access
	search := tool.NewCodeSearch(fr)
	search.Access = access
	reg.Register(reader)
	reg.Register(finder)
	reg.Register(tool.NewFileReadDiff(tool.DiffMap{}))
	reg.Register(search)
	reg.Register(&tool.CodeCommentProvider{Collector: collector})
	return reg
}
