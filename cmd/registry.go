package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/devkit-infra/devkit/internal/registry"
	"github.com/devkit-infra/devkit/internal/workspace"
)

var registryFlags struct {
	idl string
	key string
}

var registryCmd = &cobra.Command{
	Use:   "registry",
	Short: "Sign or verify the IDL repository's ownership registries (idl/devkit.yaml, idl/redis-keys.txt)",
	Long: `The ownership registries in the IDL repository are grants: which service owns
which Redis key prefix, table model or event topic. They are signed by the one
person who grants ownership (devkit registry sign, private key in
~/.config/devkit/registry.key) and every service's lint verifies the signature
with the public key compiled into devkit (rule registry-signed). A colleague
who edits them without a signature turns every make lint red until the change
is signed, so a self-granted read of another service's keys is caught at push,
not when NOPERM shows up on dev.

  devkit registry keygen   one-time: write the private key, print the public key to compile in
  devkit registry passwd   put a passphrase on the private key, or change it
  devkit registry sign     after editing the registries: rewrite idl/registry.sig
  devkit registry verify   what lint does; exit 1 with the reason when the signature does not match

sign is for a person: it shows what changed since the last signature, asks, and
refuses to run without a terminal. A key without a passphrase can be read and
used by every program its owner runs, an AI agent among them; one with a
passphrase cannot.

--idl defaults to <project>/idl when run inside the project directory, else to the
current directory.`,
}

// registryIDLDir is the directory holding the registries: --idl when given,
// the IDL repository the command runs in, else <project>/idl. That one may not
// be checked out yet: sign then reports the missing rules file, it does not
// sign the project's own devkit.yaml.
//
// registryIDLDir 是登记表所在目录：给了 --idl 用它；在 IDL 仓库里就是那个仓库；否则是 <项目>/idl。
// idl/ 还没 clone 时 sign 报登记表不存在，而不是把项目自己的 devkit.yaml 签了。
func registryIDLDir() (string, error) {
	if registryFlags.idl != "" {
		return registryFlags.idl, nil
	}
	if idl := workspace.FindIDL("."); idl != "" {
		return idl, nil
	}
	if dir := workspace.Find("."); dir != "" {
		return filepath.Join(dir, workspace.IDLDir), nil
	}
	return "", fmt.Errorf("pass --idl <dir>: not inside the project directory and no %s here", registry.RulesFile)
}

// registryKeyPath is --key, or where keygen puts the key.
func registryKeyPath() (string, error) {
	if registryFlags.key != "" {
		return registryFlags.key, nil
	}
	return registry.DefaultKeyPath()
}

var registryKeygenCmd = &cobra.Command{
	Use:   "keygen",
	Short: "Create the signing key (refuses to overwrite) and print the public key",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := registryKeyPath()
		if err != nil {
			return err
		}
		pub, err := registry.Keygen(path)
		if err != nil {
			return err
		}
		fmt.Printf("private key written to %s (mode 0600; back it up, it is the only copy)\n", path)
		fmt.Println("put a passphrase on it, or every program you run can sign with it: devkit registry passwd")
		fmt.Printf("public key (put it in internal/registry/pubkey.go and release devkit):\n%s\n", pub)
		return nil
	},
}

var registryPasswdCmd = &cobra.Command{
	Use:   "passwd",
	Short: "Put a passphrase on the signing key, or change it",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := registryKeyPath()
		if err != nil {
			return err
		}
		return setPassphrase(stdAsker(), os.Stdout, path)
	},
}

var registrySignCmd = &cobra.Command{
	Use:   "sign",
	Short: "Show what changed in the registries, ask, and sign them into idl/registry.sig",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := registryIDLDir()
		if err != nil {
			return err
		}
		path, err := registryKeyPath()
		if err != nil {
			return err
		}
		return signRegistries(stdAsker(), os.Stdout, dir, path, registry.TeamPublicKey())
	},
}

var registryVerifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Check idl/registry.sig against the registries with the compiled-in public key",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir, err := registryIDLDir()
		if err != nil {
			return err
		}
		// Verify passes a directory without a rules file (lint: nothing is
		// registered, nothing to protect); on the command line that is a
		// wrong directory, not a verified registry.
		files, err := registry.Files(dir)
		if err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("%s has no %s: nothing to verify (pass --idl <dir>)", dir, registry.RulesFile)
		}
		if err := registry.Verify(dir, registry.TeamPublicKey()); err != nil {
			fmt.Fprintf(os.Stderr, "registry: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("registry: %s signed and unchanged\n", strings.Join(files, ", "))
		return nil
	},
}

func init() {
	registryCmd.PersistentFlags().StringVar(&registryFlags.idl, "idl", "", "IDL directory (default: <project>/idl, or .)")
	registryCmd.PersistentFlags().StringVar(&registryFlags.key, "key", "", "private key file (default: ~/.config/devkit/registry.key)")
	registryCmd.AddCommand(registryKeygenCmd, registryPasswdCmd, registrySignCmd, registryVerifyCmd)
	rootCmd.AddCommand(registryCmd)
}
