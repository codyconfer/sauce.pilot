package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/spf13/cobra"
)

var gpgFingerprint = regexp.MustCompile(`^(?:[0-9A-Fa-f]{40}|[0-9A-Fa-f]{64})$`)

func newGPGCommand() *cobra.Command {
	var secret bool
	cmd := &cobra.Command{
		Use:   "gpg",
		Short: "Export and import keys using your GnuPG keyring",
	}
	export := &cobra.Command{
		Use:   "export <fingerprint> <file>",
		Short: "Export an armored public key to a new mode-0600 file",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !gpgFingerprint.MatchString(args[0]) {
				return errors.New("use the full GPG key fingerprint (40 or 64 hex digits)")
			}
			operation := "--export"
			if secret {
				operation = "--export-secret-keys"
			}
			gpg := exec.CommandContext(cmd.Context(), "gpg", "--armor", "--output", "-", operation, "--", args[0])
			gpg.Stdin, gpg.Stderr = cmd.InOrStdin(), cmd.ErrOrStderr()
			if err := exportGPGKey(gpg, args[1]); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Exported key to", args[1])
			return nil
		},
	}
	export.Flags().BoolVar(&secret, "secret", false, "export private key material instead of just the public key")
	cmd.AddCommand(export, &cobra.Command{
		Use:   "import <file>",
		Short: "Import public or private keys into your GnuPG keyring",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			if _, err := regularFile(path); err != nil {
				return err
			}
			gpg := exec.CommandContext(cmd.Context(), "gpg", "--import", "--", path)
			gpg.Stdin, gpg.Stdout, gpg.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
			if err := gpg.Run(); err != nil {
				return fmt.Errorf("gpg import: %w", err)
			}
			return nil
		},
	})
	return cmd
}

func exportGPGKey(gpg *exec.Cmd, path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("refusing to overwrite %s: %w", path, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	staged, err := stageFileFrom(path, 0o600, func(f *os.File) error {
		gpg.Stdout = f
		if err := gpg.Run(); err != nil {
			return fmt.Errorf("gpg export: %w", err)
		}
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() == 0 {
			return errors.New("gpg exported no key; check the fingerprint and keyring")
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return os.Link(staged, path)
}
