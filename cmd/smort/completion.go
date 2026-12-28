// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var completionCmd = &cobra.Command{
	Use:       "completion [bash|zsh|fish|powershell]",
	Short:     "Generate shell completion scripts",
	Long:      completionLongHelp,
	ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
	Args:      cobra.MatchAll(exactArgs(1), cobra.OnlyValidArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		switch args[0] {
		case "bash":
			return rootCmd.GenBashCompletionV2(os.Stdout, true)
		case "zsh":
			return rootCmd.GenZshCompletion(os.Stdout)
		case "fish":
			return rootCmd.GenFishCompletion(os.Stdout, true)
		case "powershell":
			return rootCmd.GenPowerShellCompletionWithDesc(os.Stdout)
		default:
			return fmt.Errorf("unsupported shell: %s", args[0])
		}
	},
}

const completionLongHelp = `Generate shell completion scripts for OCR.

To load completions:

Bash:
  $ source <(smort completion bash)
  # To load completions for each session, execute once:
  # Linux:
  $ smort completion bash > /etc/bash_completion.d/smort
  # macOS:
  $ smort completion bash > $(brew --prefix)/etc/bash_completion.d/smort

Zsh:
  # If shell completion is not already enabled in your environment,
  # you will need to enable it. You can execute the following once:
  $ echo "autoload -U compinit; compinit" >> ~/.zshrc
  # To load completions for each session, execute once:
  $ smort completion zsh > "${fpath[1]}/_smort"
  # You will need to start a new shell for this setup to take effect.

Fish:
  $ smort completion fish | source
  # To load completions for each session, execute once:
  $ smort completion fish > ~/.config/fish/completions/smort.fish

PowerShell:
  PS> smort completion powershell | Out-String | Invoke-Expression
  # To load completions for every new session, run:
  PS> smort completion powershell > smort.ps1
  # and source this file from your PowerShell profile.`
