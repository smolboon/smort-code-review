// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/smolboon/smort-code-review/internal/config/smortyaml"
	"github.com/spf13/cobra"
)

var (
	configInitRepoDir string
	configInitForce   bool

	configValidateRepoDir string
)

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Create a starter .smort.yaml configuration file",
	Long:  "Create a commented .smort.yaml file in the repository root with JSON Schema validation and sensible defaults.",
	Example: `  smort config init
  smort config init --repo /path/to/repo --force`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runConfigInit(configInitRepoDir, configInitForce)
	},
}

var configValidateCmd = &cobra.Command{
	Use:   "validate [path]",
	Short: "Validate a .smort.yaml configuration file",
	Long:  "Parse and validate a repository .smort.yaml (or explicit file path) against Smort's strict configuration rules.",
	Example: `  smort config validate
  smort config validate .smort.yaml
  smort config validate --repo /path/to/repo`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		explicit := ""
		if len(args) == 1 {
			explicit = args[0]
		}
		return runConfigValidate(explicit, configValidateRepoDir)
	},
}

func init() {
	configInitCmd.Flags().StringVar(&configInitRepoDir, "repo", "", "repository directory (default: current directory)")
	configInitCmd.Flags().BoolVar(&configInitForce, "force", false, "overwrite an existing .smort.yaml")

	configValidateCmd.Flags().StringVar(&configValidateRepoDir, "repo", "", "repository directory (default: current directory)")

	configCmd.AddCommand(configInitCmd)
	configCmd.AddCommand(configValidateCmd)
}

func runConfigInit(repoDirInput string, force bool) error {
	targetDir, err := resolveRepoDir(repoDirInput)
	if err != nil {
		return err
	}
	if existing, found, err := smortyaml.Discover(targetDir); err != nil {
		return err
	} else if found && !force {
		return fmt.Errorf("%s already exists (use --force to overwrite)", existing)
	}

	dest := filepath.Join(targetDir, smortyaml.PrimaryFilename)
	if err := os.WriteFile(dest, []byte(smortyaml.StarterYAML()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}
	fmt.Printf("Created %s\n", dest)
	return nil
}

func runConfigValidate(explicitPath, repoDirInput string) error {
	var (
		cfg  *smortyaml.Config
		path string
		err  error
	)
	if explicitPath != "" {
		path = explicitPath
		cfg, err = smortyaml.LoadFile(explicitPath)
		if err != nil {
			return err
		}
	} else {
		targetDir, rerr := resolveRepoDir(repoDirInput)
		if rerr != nil {
			return rerr
		}
		cfg, path, err = smortyaml.LoadRepo(targetDir, true)
		if err != nil {
			return err
		}
		if cfg == nil {
			return fmt.Errorf("no .smort.yaml or .smort.yml found in %s (run 'smort config init' to create one)", targetDir)
		}
	}

	inc, exc := smortyaml.SplitPathFilters(cfg.Reviews.PathFilters)
	enabledTools := 0
	for _, name := range []string{"ast-grep", "gitleaks", "semgrep", "golangci-lint", "ruff", "eslint", "biome", "shellcheck", "actionlint", "hadolint"} {
		if cfg.Reviews.Tools.ToolEnabled(name) {
			enabledTools++
		}
	}

	fmt.Printf("Valid configuration: %s\n", path)
	fmt.Printf("  profile:           %s\n", cfg.EffectiveProfile())
	fmt.Printf("  ai_slop_detection: %v\n", cfg.EffectiveAISlopDetection())
	if cfg.Reviews.Effort != "" {
		fmt.Printf("  effort:            %s\n", cfg.Reviews.Effort)
	}
	fmt.Printf("  path_filters:      %d include, %d exclude\n", len(inc), len(exc))
	fmt.Printf("  path_instructions: %d rule(s)\n", len(cfg.Reviews.PathInstructions))
	fmt.Printf("  static_analyzers:  %d/10 enabled\n", enabledTools)
	fmt.Printf("  code_guidelines:   enabled=%v auto_detect=%v\n",
		cfg.EffectiveCodeGuidelinesEnabled(), cfg.EffectiveCodeGuidelinesAutoDetect())
	return nil
}
