package cmd

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/devkit-infra/devkit/internal/gitlab"
	"github.com/devkit-infra/devkit/internal/hosts"
	"github.com/devkit-infra/devkit/internal/ui"
	"github.com/devkit-infra/devkit/internal/workspace"
)

var authFlags struct{ tokenStdin bool }

var authCmd = &cobra.Command{
	Use:   "auth <gitlab-url>",
	Short: "Save a GitLab personal access token for devkit pull, git and go",
	Long: `auth stores a personal access token for one GitLab server. It is asked for
interactively (never on the command line) and kept in ~/.devkit/hosts.yaml
(mode 600); the same token is written to ~/.netrc, which git (clone, push over
HTTPS) and go (private modules, GOPRIVATE) read, so one token serves all
three. The token needs the scopes api, read_repository, write_repository.

  devkit auth https://gitlab.example.com
  devkit auth gitlab.example.com --token-stdin < token.txt   (scripts)

Run it again to replace the token.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		host, err := hosts.Normalize(args[0])
		if err != nil {
			return err
		}
		var token string
		if authFlags.tokenStdin {
			b, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			token = strings.TrimSpace(b)
		} else {
			fmt.Printf("Personal access token for %s (scopes api, read_repository, write_repository): ", host)
			b, err := readPasswordCtx(cmd.Context(), stdinFD())
			fmt.Println()
			if err != nil {
				return fmt.Errorf("read token: %w", err)
			}
			token = strings.TrimSpace(string(b))
		}
		if token == "" {
			return fmt.Errorf("no token given")
		}
		user, err := gitlab.New(host, token).User(cmd.Context())
		if err != nil {
			return err
		}
		store, err := hosts.Load()
		if err != nil {
			return err
		}
		store.Hosts[host] = hosts.Host{Token: token, Username: user.Username}
		if err := store.Save(); err != nil {
			return err
		}
		hostname := hosts.Hostname(host)
		netrc, err := hosts.WriteNetrc(hostname, token)
		if err != nil {
			return err
		}
		fmt.Printf("%s token for %s saved (user %s)\n", ui.Stdout.Success("✓"), host, user.Username)
		if _, err := workspace.EnsureGoPrivate(cmd.Context(), hostname); err != nil {
			fmt.Printf("  token saved for devkit; %s updated for git and go\n", netrc)
			fmt.Fprintf(os.Stderr, "  %s GOPRIVATE was not set (%v); devkit pull / ngs will set GOPRIVATE=%s once Go is installed, or run `go env -w GOPRIVATE=%s`\n",
				ui.Stderr.Attention("warning:"), err, hostname, hostname)
		} else {
			goPrivate, _ := workspace.ReadGoPrivate(cmd.Context())
			if goPrivate == "" {
				goPrivate = hostname
			}
			fmt.Printf("  token saved for devkit; %s updated for git and go; GOPRIVATE=%s\n", netrc, goPrivate)
		}
		return nil
	},
}

func init() {
	authCmd.Flags().BoolVar(&authFlags.tokenStdin, "token-stdin", false, "read the token from stdin instead of asking")
	rootCmd.AddCommand(authCmd)
}
