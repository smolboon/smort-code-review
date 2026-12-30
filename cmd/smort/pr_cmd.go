// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/model"
	"github.com/smolboon/smort-code-review/internal/prrender"
	"github.com/smolboon/smort-code-review/internal/session"
	"github.com/spf13/cobra"
)

type prPublishOptions struct {
	repoDir         string
	repoSlug        string
	prNumber        int
	resultPath      string
	headSHA         string
	baseRef         string
	title           string
	body            string
	token           string
	apiBaseURL      string
	graphqlURL      string
	publishCheckRun bool
	outputPath      string
}

type prDescribeOptions struct {
	repoDir    string
	fromRef    string
	toRef      string
	title      string
	jsonOutput bool
	outPath    string
}

var prOpts prPublishOptions
var prDescribeOpts prDescribeOptions

var prCmd = &cobra.Command{
	Use:   "pr",
	Short: "Render, describe, or publish CodeRabbit-style pull request reviews",
	Long:  "Render pull request walkthroughs, generate PR descriptions from git history, run Pre-Merge Checks, and publish reviews directly to GitHub.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var prDescribeCmd = &cobra.Command{
	Use:   "describe",
	Short: "Generate a CodeRabbit-style PR description from git commits and diff stats",
	Example: `  smort pr describe
  smort pr describe --from main --to HEAD
  smort pr describe --from HEAD~3 --json --out pr-description.json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPRDescribe(prDescribeOpts, cmd.OutOrStdout())
	},
}

var prWalkthroughCmd = &cobra.Command{
	Use:   "walkthrough",
	Short: "Render a CodeRabbit-style PR walkthrough Markdown comment from a JSON review result",
	Example: `  smort review --from main --format json -o review.json
  smort pr walkthrough --result review.json --title "feat: add auth" --head-sha "$(git rev-parse HEAD)"`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPRWalkthrough(prOpts)
	},
}

var prPublishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Publish walkthrough, batched inline findings, and Pre-Merge Checks to a GitHub PR",
	Example: `  smort pr publish --repo-slug smolboon/smort-code-review --pr 42 \
    --result review.json --head-sha "$(git rev-parse HEAD)" --check-run`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPRPublish(cmd.Context(), prOpts)
	},
}

func init() {
	registerCommonPRFlags := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&prOpts.repoDir, "repo", "", "repository directory for loading .smort.yaml (default: current directory)")
		cmd.Flags().StringVar(&prOpts.resultPath, "result", "", "path to JSON output produced by 'smort review --format json'")
		cmd.Flags().StringVar(&prOpts.headSHA, "head-sha", "", "PR head commit SHA (defaults to manifest resolved_head when available)")
		cmd.Flags().StringVar(&prOpts.baseRef, "base-ref", "main", "PR base branch name")
		cmd.Flags().StringVar(&prOpts.title, "title", "", "PR title for Pre-Merge Checks")
		cmd.Flags().StringVar(&prOpts.body, "body", "", "PR description body for Pre-Merge Checks")
	}

	registerCommonPRFlags(prWalkthroughCmd)
	prWalkthroughCmd.Flags().StringVarP(&prOpts.outputPath, "output", "o", "", "write walkthrough Markdown to file (default: stdout)")

	registerCommonPRFlags(prPublishCmd)
	prPublishCmd.Flags().StringVar(&prOpts.repoSlug, "repo-slug", "", "GitHub repository in owner/repo format (default: GITHUB_REPOSITORY)")
	prPublishCmd.Flags().IntVar(&prOpts.prNumber, "pr", 0, "GitHub pull request number")
	prPublishCmd.Flags().StringVar(&prOpts.token, "token", "", "GitHub token (default: GITHUB_TOKEN)")
	prPublishCmd.Flags().StringVar(&prOpts.apiBaseURL, "api-url", "", "GitHub REST API base URL override")
	prPublishCmd.Flags().StringVar(&prOpts.graphqlURL, "graphql-url", "", "GitHub GraphQL endpoint override")
	prPublishCmd.Flags().BoolVar(&prOpts.publishCheckRun, "check-run", true, "publish Pre-Merge Checks as a GitHub Check Run")

	prDescribeCmd.Flags().StringVar(&prDescribeOpts.repoDir, "repo", ".", "root directory of the git repository")
	prDescribeCmd.Flags().StringVar(&prDescribeOpts.fromRef, "from", "", "base git ref (default: auto-detected merge-base or HEAD~1)")
	prDescribeCmd.Flags().StringVar(&prDescribeOpts.toRef, "to", "HEAD", "head git ref")
	prDescribeCmd.Flags().StringVar(&prDescribeOpts.title, "title", "", "optional PR title override")
	prDescribeCmd.Flags().BoolVar(&prDescribeOpts.jsonOutput, "json", false, "emit structured JSON output")
	prDescribeCmd.Flags().StringVar(&prDescribeOpts.outPath, "out", "", "optional output file path (default: stdout)")

	prCmd.AddCommand(prWalkthroughCmd)
	prCmd.AddCommand(prPublishCmd)
	prCmd.AddCommand(prDescribeCmd)
}

type parsedReviewResult struct {
	Comments []model.LlmComment   `json:"comments"`
	Analysis *string              `json:"analysis,omitempty"`
	Manifest *session.RunManifest `json:"manifest,omitempty"`
}

func loadReviewResultJSON(path string) (parsedReviewResult, error) {
	if strings.TrimSpace(path) == "" {
		return parsedReviewResult{}, fmt.Errorf("--result path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return parsedReviewResult{}, fmt.Errorf("read review result %s: %w", path, err)
	}
	var parsed parsedReviewResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return parsedReviewResult{}, fmt.Errorf("parse review result %s: %w", path, err)
	}
	return parsed, nil
}

func extractFileChanges(res parsedReviewResult) []prrender.FileChange {
	seen := make(map[string]bool)
	var files []prrender.FileChange
	if res.Manifest != nil {
		for _, item := range res.Manifest.Coverage.Selected {
			if item.Path == "" || seen[item.Path] {
				continue
			}
			seen[item.Path] = true
			status := "modified"
			if item.OldPath != "" && item.OldPath != item.Path {
				status = "renamed"
			}
			files = append(files, prrender.FileChange{
				Path:    item.Path,
				OldPath: item.OldPath,
				Status:  status,
			})
		}
	}
	for _, c := range res.Comments {
		if c.Path == "" || seen[c.Path] {
			continue
		}
		seen[c.Path] = true
		files = append(files, prrender.FileChange{
			Path:   c.Path,
			Status: "modified",
		})
	}
	return files
}

func loadPRConfig(repoDirInput string) (*smortyaml.Config, error) {
	if repoDirInput == "" {
		wd, err := os.Getwd()
		if err != nil {
			return smortyaml.Default(), nil
		}
		repoDirInput = wd
	}
	cfg, _, err := smortyaml.LoadRepo(repoDirInput, false)
	if err != nil {
		return nil, fmt.Errorf("load .smort.yaml: %w", err)
	}
	if cfg == nil {
		return smortyaml.Default(), nil
	}
	return smortyaml.Merge(smortyaml.Default(), cfg), nil
}

func runPRWalkthrough(opts prPublishOptions) error {
	parsed, err := loadReviewResultJSON(opts.resultPath)
	if err != nil {
		return err
	}
	cfg, err := loadPRConfig(opts.repoDir)
	if err != nil {
		return err
	}

	headSHA := opts.headSHA
	if headSHA == "" && parsed.Manifest != nil {
		headSHA = parsed.Manifest.Input.ResolvedHead
	}
	files := extractFileChanges(parsed)

	var actionable int
	var nitpicks, outsideDiff []model.LlmComment
	for _, c := range parsed.Comments {
		switch {
		case prrender.IsNitpick(c):
			nitpicks = append(nitpicks, c)
		case c.Path == "" || c.StartLine <= 0:
			outsideDiff = append(outsideDiff, c)
		default:
			actionable++
		}
	}

	var highLevel string
	if parsed.Analysis != nil {
		highLevel = strings.TrimSpace(*parsed.Analysis)
	}

	var checks *prrender.PreMergeReport
	if opts.title != "" || opts.body != "" {
		rep := prrender.EvaluatePreMergeChecks(prrender.PRMetadata{
			Title:      opts.title,
			Body:       opts.body,
			HeadSHA:    headSHA,
			BaseBranch: opts.baseRef,
			Files:      files,
		}, cfg.Reviews.PreMergeChecks)
		checks = &rep
	}

	markdown := prrender.RenderWalkthrough(prrender.WalkthroughInput{
		Title:            opts.title,
		BaseRef:          opts.baseRef,
		HeadSHA:          headSHA,
		HighLevelSummary: highLevel,
		Files:            files,
		ActionableCount:  actionable,
		Nitpicks:         nitpicks,
		OutsideDiff:      outsideDiff,
		PreMergeChecks:   checks,
		Config:           cfg,
	})

	if opts.outputPath != "" && opts.outputPath != "-" {
		if err := os.WriteFile(opts.outputPath, []byte(markdown+"\n"), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", opts.outputPath, err)
		}
		return nil
	}
	fmt.Println(markdown)
	return nil
}

func runPRPublish(ctx context.Context, opts prPublishOptions) error {
	slug := strings.TrimSpace(opts.repoSlug)
	if slug == "" {
		slug = strings.TrimSpace(os.Getenv("GITHUB_REPOSITORY"))
	}
	owner, repo, ok := strings.Cut(slug, "/")
	if !ok || owner == "" || repo == "" {
		return fmt.Errorf("--repo-slug must be in owner/repo format (or set GITHUB_REPOSITORY)")
	}
	if opts.prNumber <= 0 {
		return fmt.Errorf("--pr must be a positive pull request number")
	}
	token := strings.TrimSpace(opts.token)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	if token == "" {
		return fmt.Errorf("GitHub token required via --token or GITHUB_TOKEN")
	}

	parsed, err := loadReviewResultJSON(opts.resultPath)
	if err != nil {
		return err
	}
	cfg, err := loadPRConfig(opts.repoDir)
	if err != nil {
		return err
	}

	headSHA := opts.headSHA
	if headSHA == "" && parsed.Manifest != nil {
		headSHA = parsed.Manifest.Input.ResolvedHead
	}
	files := extractFileChanges(parsed)
	var highLevel string
	if parsed.Analysis != nil {
		highLevel = strings.TrimSpace(*parsed.Analysis)
	}

	client := githubpub.NewClient(token)
	if opts.apiBaseURL != "" {
		client.BaseURL = opts.apiBaseURL
	}
	if opts.graphqlURL != "" {
		client.GraphQLURL = opts.graphqlURL
	}

	stats, err := githubpub.PublishReview(ctx, client, githubpub.PublishRequest{
		Owner:    owner,
		Repo:     repo,
		PRNumber: opts.prNumber,
		HeadSHA:  headSHA,
		PR: prrender.PRMetadata{
			Title:      opts.title,
			Body:       opts.body,
			HeadSHA:    headSHA,
			BaseBranch: opts.baseRef,
			Files:      files,
		},
		HighLevelSummary: highLevel,
		Comments:         parsed.Comments,
		Config:           cfg,
		PublishCheckRun:  opts.publishCheckRun,
	})
	if err != nil {
		return err
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(stats)
}

// gitEmptyTreeSHA is Git's canonical empty tree object used when diffing a
// repository's root commit that has no parent.
const gitEmptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// PRDescribeFile holds per-file diff statistics for `smort pr describe`.
type PRDescribeFile struct {
	Path      string `json:"path"`
	OldPath   string `json:"old_path,omitempty"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

// PRDescription is the structured output of `smort pr describe`.
type PRDescription struct {
	Title        string           `json:"title"`
	Summary      string           `json:"summary"`
	ChangeType   string           `json:"change_type"`
	LinkedIssues []string         `json:"linked_issues"`
	Files        []PRDescribeFile `json:"files"`
	Checklist    []string         `json:"checklist"`
	Markdown     string           `json:"markdown"`
}

type prCommit struct {
	Subject string
	Body    string
}

type dirHotspot struct {
	Dir       string
	Files     int
	Additions int
	Deletions int
}

var (
	conventionalPrefixRe = regexp.MustCompile(`(?i)^(feat|feature|fix|bugfix|hotfix|security|refactor|perf|docs?|tests?|chore|ci|build|style|deps)(?:\([^)]+\))?!?:`)
	linkedIssueRe        = regexp.MustCompile(`(?i)\b(fix(?:es|ed)?|close[sd]?|resolve[sd]?)\s*:?\s*((?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#\d+)`)
)

func runPRDescribe(opts prDescribeOptions, out io.Writer) error {
	if outPath := strings.TrimSpace(opts.outPath); outPath != "" && outPath != "-" {
		if st, err := os.Stat(outPath); err == nil && st.IsDir() {
			return fmt.Errorf("--out %q is a directory", outPath)
		}
	}

	desc, err := buildPRDescription(opts)
	if err != nil {
		return err
	}

	var payload []byte
	if opts.jsonOutput {
		encoded, err := json.MarshalIndent(desc, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal pr description: %w", err)
		}
		payload = append(encoded, '\n')
	} else {
		payload = []byte(desc.Markdown + "\n")
	}

	if outPath := strings.TrimSpace(opts.outPath); outPath != "" && outPath != "-" {
		if dir := filepath.Dir(outPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("create output directory %s: %w", dir, err)
			}
		}
		if err := os.WriteFile(outPath, payload, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", outPath, err)
		}
		return nil
	}
	if out == nil {
		out = os.Stdout
	}
	_, err = out.Write(payload)
	return err
}

func buildPRDescription(opts prDescribeOptions) (PRDescription, error) {
	repoInput := strings.TrimSpace(opts.repoDir)
	if repoInput == "" {
		repoInput = "."
	}
	repoDir, _, err := resolveWorkingDir(repoInput, true)
	if err != nil {
		return PRDescription{}, err
	}

	toRef := strings.TrimSpace(opts.toRef)
	if toRef == "" {
		toRef = "HEAD"
	}
	fromSHA, toSHA, rangeLabel, isRoot, err := resolvePRDescribeRange(repoDir, strings.TrimSpace(opts.fromRef), toRef)
	if err != nil {
		return PRDescription{}, err
	}

	commits, err := collectPRCommits(repoDir, fromSHA, toSHA, isRoot)
	if err != nil {
		return PRDescription{}, err
	}
	files, err := collectPRFileStats(repoDir, fromSHA, toSHA)
	if err != nil {
		return PRDescription{}, err
	}

	hotspots := computeDirHotspots(files)
	changeType := inferPRChangeType(opts.title, commits, files)
	title := inferPRTitle(opts.title, changeType, commits, hotspots)
	linkedIssues := extractLinkedIssues(opts.title, commits)
	summary := buildPRSummary(changeType, commits, files, hotspots)
	checklist := buildPRChecklist(changeType, files, linkedIssues)

	desc := PRDescription{
		Title:        title,
		Summary:      summary,
		ChangeType:   changeType,
		LinkedIssues: linkedIssues,
		Files:        files,
		Checklist:    checklist,
	}
	desc.Markdown = renderPRDescriptionMarkdown(desc, rangeLabel, commits, hotspots)
	return desc, nil
}

func resolvePRDescribeRange(repoDir, fromRef, toRef string) (fromSHA, toSHA, rangeLabel string, isRoot bool, err error) {
	toSHA, err = verifyGitCommitSHA(repoDir, "--to", toRef)
	if err != nil {
		return "", "", "", false, err
	}
	if fromRef != "" {
		fromSHA, err = verifyGitCommitSHA(repoDir, "--from", fromRef)
		if err != nil {
			return "", "", "", false, err
		}
		return fromSHA, toSHA, fmt.Sprintf("%s..%s", fromRef, toRef), false, nil
	}

	// Auto-detect merge-base against common default branches when HEAD has diverged.
	for _, base := range []string{"origin/main", "main", "origin/master", "master"} {
		baseSHA, bErr := verifyGitCommitSHA(repoDir, "--from", base)
		if bErr != nil || baseSHA == toSHA {
			continue
		}
		mbOut, mbErr := runGitCmdStdout(repoDir, "merge-base", baseSHA, toSHA)
		if mbErr != nil {
			continue
		}
		mbSHA := strings.TrimSpace(string(mbOut))
		if mbSHA != "" && mbSHA != toSHA {
			return mbSHA, toSHA, fmt.Sprintf("%s..%s", base, toRef), false, nil
		}
	}

	// Fall back to direct parent commit, or empty tree for a single-commit repo.
	parentRef := toRef + "~1"
	if parentSHA, pErr := verifyGitCommitSHA(repoDir, "--from", parentRef); pErr == nil {
		return parentSHA, toSHA, fmt.Sprintf("%s..%s", parentRef, toRef), false, nil
	}
	return gitEmptyTreeSHA, toSHA, toRef, true, nil
}

func verifyGitCommitSHA(repoDir, flagName, ref string) (string, error) {
	if strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("%s value %q is not a valid git ref: refs must not start with '-'", flagName, ref)
	}
	out, err := runGitCmdStdout(repoDir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%s value %q is not a valid commit ref", flagName, ref)
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("%s value %q is not a valid commit ref", flagName, ref)
	}
	return sha, nil
}

func collectPRCommits(repoDir, fromSHA, toSHA string, isRoot bool) ([]prCommit, error) {
	var args []string
	if isRoot {
		args = []string{"log", "-1", "--no-show-signature", "--format=%s%x1f%b%x1e", toSHA}
	} else {
		args = []string{"log", "--reverse", "--no-show-signature", "--format=%s%x1f%b%x1e", fromSHA + ".." + toSHA}
	}
	out, err := runGitCmdStdout(repoDir, args...)
	if err != nil {
		return nil, fmt.Errorf("git log failed: %w", err)
	}
	commits := make([]prCommit, 0)
	for _, rec := range strings.Split(string(out), "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		subj, body, _ := strings.Cut(rec, "\x1f")
		commits = append(commits, prCommit{
			Subject: strings.TrimSpace(subj),
			Body:    strings.TrimSpace(body),
		})
	}
	return commits, nil
}

func collectPRFileStats(repoDir, fromSHA, toSHA string) ([]PRDescribeFile, error) {
	nsOut, err := runGitCmdStdout(repoDir, "diff", "--name-status", "-z", "--find-renames", fromSHA, toSHA, "--")
	if err != nil {
		return nil, fmt.Errorf("git diff --name-status failed: %w", err)
	}
	numOut, err := runGitCmdStdout(repoDir, "diff", "--numstat", "-z", "--find-renames", fromSHA, toSHA, "--")
	if err != nil {
		return nil, fmt.Errorf("git diff --numstat failed: %w", err)
	}

	byPath := make(map[string]*PRDescribeFile)
	order := make([]string, 0)
	ensureFile := func(p string) *PRDescribeFile {
		if f, ok := byPath[p]; ok {
			return f
		}
		f := &PRDescribeFile{Path: p, Status: "modified"}
		byPath[p] = f
		order = append(order, p)
		return f
	}

	// Parse --name-status -z: <status>\0<path>\0 (or <status>\0<old>\0<new>\0 for R/C).
	nsParts := strings.Split(string(nsOut), "\x00")
	for i := 0; i < len(nsParts); i++ {
		code := nsParts[i]
		if code == "" {
			continue
		}
		if strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C") {
			if i+2 >= len(nsParts) {
				break
			}
			oldP, newP := nsParts[i+1], nsParts[i+2]
			i += 2
			f := ensureFile(newP)
			f.OldPath = oldP
			f.Status = mapGitStatusCode(code)
			continue
		}
		if i+1 >= len(nsParts) {
			break
		}
		p := nsParts[i+1]
		i++
		f := ensureFile(p)
		f.Status = mapGitStatusCode(code)
	}

	// Parse --numstat -z: <add>\t<del>\t<path>\0 (or <add>\t<del>\t\0<old>\0<new>\0 for R/C).
	numParts := strings.Split(string(numOut), "\x00")
	for i := 0; i < len(numParts); i++ {
		entry := numParts[i]
		if entry == "" {
			continue
		}
		fields := strings.SplitN(entry, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		p := fields[2]
		oldP := ""
		if p == "" {
			if i+2 >= len(numParts) {
				break
			}
			oldP = numParts[i+1]
			p = numParts[i+2]
			i += 2
		}
		f := ensureFile(p)
		if oldP != "" && f.OldPath == "" {
			f.OldPath = oldP
		}
		if fields[0] == "-" || fields[1] == "-" {
			f.Binary = true
			continue
		}
		add, _ := strconv.Atoi(fields[0])
		del, _ := strconv.Atoi(fields[1])
		f.Additions = add
		f.Deletions = del
	}

	sort.Strings(order)
	files := make([]PRDescribeFile, 0, len(order))
	for _, p := range order {
		files = append(files, *byPath[p])
	}
	return files, nil
}

func mapGitStatusCode(code string) string {
	switch {
	case strings.HasPrefix(code, "A"):
		return "added"
	case strings.HasPrefix(code, "D"):
		return "deleted"
	case strings.HasPrefix(code, "R"):
		return "renamed"
	case strings.HasPrefix(code, "C"):
		return "copied"
	default:
		return "modified"
	}
}

func mapConventionalCategory(prefix string) string {
	switch strings.ToLower(strings.TrimSpace(prefix)) {
	case "feat", "feature":
		return "feat"
	case "fix", "bugfix", "hotfix", "security":
		return "fix"
	case "refactor", "perf":
		return "refactor"
	case "doc", "docs":
		return "docs"
	case "test", "tests":
		return "test"
	default:
		return "chore"
	}
}

func inferPRChangeType(titleOverride string, commits []prCommit, files []PRDescribeFile) string {
	if m := conventionalPrefixRe.FindStringSubmatch(strings.TrimSpace(titleOverride)); len(m) > 1 {
		return mapConventionalCategory(m[1])
	}

	counts := make(map[string]int)
	for _, c := range commits {
		if m := conventionalPrefixRe.FindStringSubmatch(c.Subject); len(m) > 1 {
			counts[mapConventionalCategory(m[1])]++
		}
	}
	priority := []string{"feat", "fix", "refactor", "test", "docs", "chore"}
	bestType := ""
	bestCount := 0
	for _, cat := range priority {
		if counts[cat] > bestCount {
			bestType = cat
			bestCount = counts[cat]
		}
	}
	if bestType != "" {
		return bestType
	}

	// Fall back to commit subject keywords when commits are not conventional.
	for _, c := range commits {
		lower := strings.ToLower(c.Subject)
		switch {
		case containsAnyWord(lower, "fix", "bug", "resolve", "patch", "crash"):
			counts["fix"]++
		case containsAnyWord(lower, "add", "implement", "introduce", "support", "enable"):
			counts["feat"]++
		case containsAnyWord(lower, "refactor", "simplify", "extract", "cleanup"):
			counts["refactor"]++
		case containsAnyWord(lower, "doc", "docs", "readme", "guide"):
			counts["docs"]++
		case containsAnyWord(lower, "test", "tests", "spec"):
			counts["test"]++
		}
	}
	for _, cat := range priority {
		if counts[cat] > bestCount {
			bestType = cat
			bestCount = counts[cat]
		}
	}
	if bestType != "" {
		return bestType
	}

	// Fall back to diff file classification.
	if len(files) > 0 {
		allDocs, allTests, allConfig := true, true, true
		added := 0
		for _, f := range files {
			if !isDocPath(f.Path) {
				allDocs = false
			}
			if !isTestPath(f.Path) {
				allTests = false
			}
			if !isConfigPath(f.Path) {
				allConfig = false
			}
			if f.Status == "added" {
				added++
			}
		}
		switch {
		case allDocs:
			return "docs"
		case allTests:
			return "test"
		case allConfig:
			return "chore"
		case added > len(files)/2:
			return "feat"
		}
	}
	return "chore"
}

func containsAnyWord(lower string, words ...string) bool {
	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	for _, tok := range tokens {
		for _, w := range words {
			if tok == w {
				return true
			}
		}
	}
	return false
}

func isDocPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".md") || strings.HasPrefix(lower, "docs/") || strings.HasPrefix(lower, "pages/")
}

func isTestPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, "_test.go") ||
		strings.Contains(lower, ".test.") ||
		strings.Contains(lower, ".spec.") ||
		strings.HasPrefix(lower, "test/") ||
		strings.HasPrefix(lower, "tests/")
}

func isConfigPath(p string) bool {
	lower := strings.ToLower(p)
	base := path.Base(lower)
	return strings.HasPrefix(lower, ".github/") ||
		base == "makefile" ||
		base == "go.mod" ||
		base == "go.sum" ||
		strings.HasSuffix(lower, ".yml") ||
		strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".json")
}

func inferPRTitle(titleOverride, changeType string, commits []prCommit, hotspots []dirHotspot) string {
	if t := strings.TrimSpace(titleOverride); t != "" {
		return t
	}
	var primary string
	for _, c := range commits {
		if c.Subject == "" || strings.HasPrefix(c.Subject, "Merge ") {
			continue
		}
		if m := conventionalPrefixRe.FindStringSubmatch(c.Subject); len(m) > 1 && mapConventionalCategory(m[1]) == changeType {
			return c.Subject
		}
		if primary == "" {
			primary = c.Subject
		}
	}
	if primary == "" && len(commits) > 0 {
		primary = commits[0].Subject
	}
	if primary != "" {
		if conventionalPrefixRe.MatchString(primary) {
			return primary
		}
		return fmt.Sprintf("%s: %s", changeType, lowerFirstASCII(primary))
	}
	if len(hotspots) > 0 && hotspots[0].Dir != "." {
		return fmt.Sprintf("%s: update %s", changeType, hotspots[0].Dir)
	}
	return fmt.Sprintf("%s: update repository", changeType)
}

func lowerFirstASCII(s string) string {
	if len(s) == 0 {
		return s
	}
	if s[0] >= 'A' && s[0] <= 'Z' && (len(s) == 1 || (s[1] >= 'a' && s[1] <= 'z')) {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

func extractLinkedIssues(titleOverride string, commits []prCommit) []string {
	seen := make(map[string]bool)
	linked := make([]string, 0)
	scan := func(text string) {
		for _, match := range linkedIssueRe.FindAllStringSubmatch(text, -1) {
			if len(match) < 3 {
				continue
			}
			ref := match[2]
			key := strings.ToLower(ref)
			if seen[key] {
				continue
			}
			seen[key] = true
			action := canonicalIssueAction(match[1])
			linked = append(linked, fmt.Sprintf("%s %s", action, ref))
		}
	}
	scan(titleOverride)
	for _, c := range commits {
		scan(c.Subject)
		scan(c.Body)
	}
	return linked
}

func canonicalIssueAction(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(lower, "close"):
		return "Closes"
	case strings.HasPrefix(lower, "resolve"):
		return "Resolves"
	default:
		return "Fixes"
	}
}

func hotspotDir(filePath string) string {
	p := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
	dir := path.Dir(p)
	if dir == "." || dir == "/" || dir == "" {
		return "."
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	if len(parts) > 2 {
		return strings.Join(parts[:2], "/")
	}
	return strings.Join(parts, "/")
}

func computeDirHotspots(files []PRDescribeFile) []dirHotspot {
	byDir := make(map[string]*dirHotspot)
	for _, f := range files {
		d := hotspotDir(f.Path)
		h, ok := byDir[d]
		if !ok {
			h = &dirHotspot{Dir: d}
			byDir[d] = h
		}
		h.Files++
		h.Additions += f.Additions
		h.Deletions += f.Deletions
	}
	hotspots := make([]dirHotspot, 0, len(byDir))
	for _, h := range byDir {
		hotspots = append(hotspots, *h)
	}
	sort.Slice(hotspots, func(i, j int) bool {
		ci := hotspots[i].Additions + hotspots[i].Deletions
		cj := hotspots[j].Additions + hotspots[j].Deletions
		if ci != cj {
			return ci > cj
		}
		if hotspots[i].Files != hotspots[j].Files {
			return hotspots[i].Files > hotspots[j].Files
		}
		return hotspots[i].Dir < hotspots[j].Dir
	})
	return hotspots
}

func buildPRSummary(changeType string, commits []prCommit, files []PRDescribeFile, hotspots []dirHotspot) string {
	totalAdd, totalDel := 0, 0
	for _, f := range files {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}
	verb := map[string]string{
		"feat":     "Introduces new functionality",
		"fix":      "Fixes issues",
		"refactor": "Refactors code",
		"docs":     "Updates documentation",
		"test":     "Adds or updates tests",
		"chore":    "Performs maintenance updates",
	}[changeType]
	if verb == "" {
		verb = "Updates code"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s across %d %s (+%d / -%d) in %d %s",
		verb, len(files), plural(len(files), "file"), totalAdd, totalDel, len(commits), plural(len(commits), "commit"))
	if len(hotspots) > 0 {
		limit := min(len(hotspots), 3)
		dirs := make([]string, 0, limit)
		for _, h := range hotspots[:limit] {
			dirs = append(dirs, fmt.Sprintf("`%s`", h.Dir))
		}
		fmt.Fprintf(&sb, ", concentrated in %s", strings.Join(dirs, ", "))
	}
	sb.WriteString(".")
	return sb.String()
}

func buildPRChecklist(changeType string, files []PRDescribeFile, linkedIssues []string) []string {
	hasTests, hasCLIOrAPI := false, false
	for _, f := range files {
		if isTestPath(f.Path) {
			hasTests = true
		}
		if strings.HasPrefix(f.Path, "cmd/") || strings.HasPrefix(f.Path, "api/") {
			hasCLIOrAPI = true
		}
	}

	checklist := []string{
		"Verify PR title, summary, and change scope match the diff",
	}
	if hasTests {
		checklist = append(checklist, "Confirm added and updated unit tests pass and cover edge cases")
	} else {
		checklist = append(checklist, "Add or update unit tests covering the modified behavior")
	}
	if changeType == "feat" || changeType == "fix" {
		checklist = append(checklist, "Verify error handling, input validation, and backward compatibility")
	}
	if hasCLIOrAPI {
		checklist = append(checklist, "Verify CLI flags, exit codes, and documentation remain consistent")
	}
	if len(linkedIssues) > 0 {
		checklist = append(checklist, fmt.Sprintf("Confirm acceptance criteria are satisfied for %s", strings.Join(linkedIssues, ", ")))
	}
	checklist = append(checklist, "Run formatting, linting, static checks, and full test suite")
	return checklist
}

func renderPRDescriptionMarkdown(desc PRDescription, rangeLabel string, commits []prCommit, hotspots []dirHotspot) string {
	totalAdd, totalDel := 0, 0
	for _, f := range desc.Files {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s\n\n", desc.Title)
	fmt.Fprintf(&sb, "**Type:** `%s` | **Range:** `%s` | **Commits:** %d | **Files:** %d (`+%d` / `-%d`)\n\n",
		desc.ChangeType, rangeLabel, len(commits), len(desc.Files), totalAdd, totalDel)

	sb.WriteString("## Summary\n\n")
	sb.WriteString(desc.Summary)
	sb.WriteString("\n")

	if len(hotspots) > 0 {
		sb.WriteString("\n### Directory Hotspots\n\n")
		for _, h := range hotspots {
			fmt.Fprintf(&sb, "- `%s` — %d %s (`+%d` / `-%d`)\n",
				h.Dir, h.Files, plural(h.Files, "file"), h.Additions, h.Deletions)
		}
	}

	if len(commits) > 0 {
		sb.WriteString("\n### Commits\n\n")
		for _, c := range commits {
			if c.Subject != "" {
				fmt.Fprintf(&sb, "- %s\n", c.Subject)
			}
		}
	}

	sb.WriteString("\n## Key Changes\n\n")
	if len(desc.Files) == 0 {
		sb.WriteString("_No file changes detected in range._\n")
	} else {
		sb.WriteString("| File | Status | Changes |\n")
		sb.WriteString("| --- | --- | --- |\n")
		for _, f := range desc.Files {
			displayPath := fmt.Sprintf("`%s`", f.Path)
			if f.OldPath != "" && f.OldPath != f.Path {
				displayPath = fmt.Sprintf("`%s` -> `%s`", f.OldPath, f.Path)
			}
			changes := fmt.Sprintf("`+%d / -%d`", f.Additions, f.Deletions)
			if f.Binary {
				changes = "`binary`"
			}
			fmt.Fprintf(&sb, "| %s | %s | %s |\n", displayPath, f.Status, changes)
		}
	}

	sb.WriteString("\n## Linked Issues\n\n")
	if len(desc.LinkedIssues) == 0 {
		sb.WriteString("_No linked issues detected._\n")
	} else {
		for _, issue := range desc.LinkedIssues {
			fmt.Fprintf(&sb, "- %s\n", issue)
		}
	}

	sb.WriteString("\n## Testing / Review Checklist\n\n")
	for _, item := range desc.Checklist {
		fmt.Fprintf(&sb, "- [ ] %s\n", item)
	}

	return strings.TrimRight(sb.String(), "\n")
}
