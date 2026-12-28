// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/spf13/cobra"
)

var (
	learningsListScope  string
	learningsListRepo   string
	learningsListQuery  string
	learningsListFormat string

	learningsAddScope string
	learningsAddRepo  string
	learningsAddPath  string
)

var learningsCmd = &cobra.Command{
	Use:   "learnings",
	Short: "Manage persistent team and repository review learnings",
	Long:  "List, add, search, and remove durable review conventions stored in ~/.smort/learnings.json.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var learningsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List stored review learnings",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLearningsList(os.Stdout, learningsListScope, learningsListRepo, learningsListQuery, learningsListFormat)
	},
}

var learningsAddCmd = &cobra.Command{
	Use:     "add <rule>",
	Short:   "Add a durable review learning",
	Example: `  smort learnings add "Always close HTTP response bodies" --scope repo --path "**/*.go"`,
	Args:    exactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLearningsAdd(os.Stdout, args[0], learningsAddScope, learningsAddRepo, learningsAddPath)
	},
}

var learningsRmCmd = &cobra.Command{
	Use:     "rm <id>",
	Aliases: []string{"delete", "remove"},
	Short:   "Remove a stored learning by ID",
	Args:    exactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLearningsRm(os.Stdout, args[0])
	},
}

func init() {
	learningsListCmd.Flags().StringVar(&learningsListScope, "scope", "", "filter by scope: repo | org | global")
	learningsListCmd.Flags().StringVar(&learningsListRepo, "repo", "", "filter by repository slug (owner/repo)")
	learningsListCmd.Flags().StringVar(&learningsListQuery, "query", "", "substring search query")
	learningsListCmd.Flags().StringVarP(&learningsListFormat, "format", "f", "text", "output format: text or json")

	learningsAddCmd.Flags().StringVar(&learningsAddScope, "scope", knowledge.ScopeRepo, "learning scope: repo | org | global")
	learningsAddCmd.Flags().StringVar(&learningsAddRepo, "repo", "", "repository slug (owner/repo)")
	learningsAddCmd.Flags().StringVar(&learningsAddPath, "path", "", "optional file glob pattern (e.g. 'internal/api/**/*.go')")

	learningsCmd.AddCommand(learningsListCmd)
	learningsCmd.AddCommand(learningsAddCmd)
	learningsCmd.AddCommand(learningsRmCmd)
}

func runLearningsList(out io.Writer, scope, repo, query, format string) error {
	store, err := knowledge.OpenDefault()
	if err != nil {
		return err
	}
	items := store.List(knowledge.ListFilter{Scope: scope, Repo: repo, Query: query})
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "No learnings stored. Add one with: smort learnings add \"<rule>\"")
		return nil
	}
	for _, item := range items {
		meta := item.Scope
		if item.Repo != "" {
			meta += ":" + item.Repo
		}
		if item.PathGlob != "" {
			meta += " (" + item.PathGlob + ")"
		}
		fmt.Fprintf(out, "%s  [%s]  %s\n", item.ID, meta, item.Rule)
	}
	return nil
}

func runLearningsAdd(out io.Writer, rule, scope, repo, pathGlob string) error {
	store, err := knowledge.OpenDefault()
	if err != nil {
		return err
	}
	saved, err := store.Add(knowledge.Learning{
		Scope:    scope,
		Repo:     repo,
		PathGlob: pathGlob,
		Rule:     rule,
		Source:   "cli",
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved learning %s (%s): %s\n", saved.ID, saved.Scope, saved.Rule)
	return nil
}

func runLearningsRm(out io.Writer, id string) error {
	store, err := knowledge.OpenDefault()
	if err != nil {
		return err
	}
	deleted, err := store.Delete(strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if !deleted {
		return fmt.Errorf("learning %q not found", id)
	}
	fmt.Fprintf(out, "Removed learning %s\n", id)
	return nil
}
