// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Package worker executes ephemeral Smort PR review, @smort chat, Finishing
// Touches, and thread-resolution jobs end-to-end inside a sandboxed workspace.
package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/smolboon/smort-code-review/internal/prrender"
)

// CheckoutOptions controls fetching a PR's base and head commits safely without
// writing credentials into .git/config.
type CheckoutOptions struct {
	CloneURL string
	Token    string
	BaseSHA  string
	HeadSHA  string
	PRNumber int
}

// PrepareRepo performs a blobless shallow fetch of BaseSHA and HeadSHA into an
// ephemeral temp directory and checks out HeadSHA detached. Returns the repo
// directory and a cleanup function.
func PrepareRepo(ctx context.Context, opts CheckoutOptions) (string, func(), error) {
	if strings.TrimSpace(opts.CloneURL) == "" {
		return "", nil, fmt.Errorf("clone URL is required")
	}
	if strings.TrimSpace(opts.HeadSHA) == "" {
		return "", nil, fmt.Errorf("head SHA is required")
	}

	dir, err := os.MkdirTemp("", "smort-worker-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temp workspace: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	if err := runGitSafe(ctx, dir, opts.Token, "init", "--quiet"); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("git init: %w", err)
	}
	if err := runGitSafe(ctx, dir, opts.Token, "remote", "add", "origin", opts.CloneURL); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("git remote add: %w", err)
	}

	refs := []string{opts.HeadSHA}
	if opts.BaseSHA != "" && opts.BaseSHA != opts.HeadSHA {
		refs = append([]string{opts.BaseSHA}, refs...)
	}
	// Fetch shallow history with materialized blobs while ephemeral auth headers
	// are active so subsequent offline git commands need no stored credentials.
	fetchArgs := append([]string{"fetch", "--quiet", "--depth=50", "origin"}, refs...)
	if err := runGitSafe(ctx, dir, opts.Token, fetchArgs...); err != nil {
		fallbackArgs := append([]string{"fetch", "--quiet", "origin"}, refs...)
		if ferr := runGitSafe(ctx, dir, opts.Token, fallbackArgs...); ferr != nil {
			cleanup()
			return "", nil, fmt.Errorf("git fetch PR commits: %w", ferr)
		}
	}
	// If base and head diverged by more than 50 commits, deepen history so merge-base resolves.
	if opts.BaseSHA != "" && opts.BaseSHA != opts.HeadSHA {
		if _, mbErr := gitOutput(ctx, dir, "merge-base", opts.BaseSHA, opts.HeadSHA); mbErr != nil {
			unshallowArgs := append([]string{"fetch", "--quiet", "--unshallow", "origin"}, refs...)
			if uerr := runGitSafe(ctx, dir, opts.Token, unshallowArgs...); uerr != nil {
				deepArgs := append([]string{"fetch", "--quiet", "origin"}, refs...)
				_ = runGitSafe(ctx, dir, opts.Token, deepArgs...)
			}
		}
	}
	if err := runGitSafe(ctx, dir, opts.Token, "checkout", "--quiet", "--detach", opts.HeadSHA); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("git checkout head: %w", err)
	}
	return dir, cleanup, nil
}

// CollectGitFileChanges extracts changed files and +/- churn counts for base..head.
func CollectGitFileChanges(ctx context.Context, repoDir, baseRef, headRef string) ([]prrender.FileChange, error) {
	if repoDir == "" || baseRef == "" || headRef == "" {
		return nil, nil
	}
	rangeSpec := baseRef + ".." + headRef
	numOut, err := gitOutput(ctx, repoDir, "-c", "core.quotepath=false", "diff", "--numstat", rangeSpec)
	if err != nil {
		return nil, err
	}
	statusOut, err := gitOutput(ctx, repoDir, "-c", "core.quotepath=false", "diff", "--name-status", rangeSpec)
	if err != nil {
		return nil, err
	}

	statusMap := make(map[string]struct{ status, oldPath string })
	for line := range strings.SplitSeq(strings.TrimSpace(string(statusOut)), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 2 {
			continue
		}
		code := cols[0]
		switch {
		case strings.HasPrefix(code, "R") && len(cols) >= 3:
			statusMap[cols[2]] = struct{ status, oldPath string }{"renamed", cols[1]}
		case code == "A":
			statusMap[cols[1]] = struct{ status, oldPath string }{"added", ""}
		case code == "D":
			statusMap[cols[1]] = struct{ status, oldPath string }{"deleted", ""}
		default:
			statusMap[cols[1]] = struct{ status, oldPath string }{"modified", ""}
		}
	}

	var changes []prrender.FileChange
	for line := range strings.SplitSeq(strings.TrimSpace(string(numOut)), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < 3 {
			continue
		}
		ins, _ := strconv.Atoi(cols[0])
		del, _ := strconv.Atoi(cols[1])
		path := cols[len(cols)-1]
		st := statusMap[path]
		status := st.status
		if status == "" {
			status = "modified"
		}
		changes = append(changes, prrender.FileChange{
			Path:       path,
			OldPath:    st.oldPath,
			Status:     status,
			Insertions: ins,
			Deletions:  del,
		})
	}
	return changes, nil
}

func runGitSafe(ctx context.Context, dir, token string, args ...string) error {
	fullArgs := make([]string, 0, len(args)+4)
	if token != "" {
		// Pass bearer auth only via ephemeral command-line config so the token
		// is never persisted to .git/config on disk.
		basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		fullArgs = append(fullArgs, "-c", "http.extraHeader=AUTHORIZATION: basic "+basic)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Scrub token if git ever echoed config context in stderr.
		msg := strings.TrimSpace(stderr.String())
		if token != "" {
			msg = strings.ReplaceAll(msg, token, "[redacted]")
		}
		return fmt.Errorf("%v: %s", err, msg)
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
