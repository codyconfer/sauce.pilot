package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"

	"github.com/spf13/cobra"
)

const sauceURL = "https://github.com/codyconfer/sauce.nix.git"

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "sauce.pilot", Short: "Set up sauce.nix on NixOS", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(&cobra.Command{
		Use:   "clone",
		Short: "Clone codyconfer/sauce.nix to ~/sauce.nix",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			dest := filepath.Join(home, "sauce.nix")
			git := exec.CommandContext(cmd.Context(), "git", "clone", "--", sauceURL, dest)
			git.Stdout, git.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return cloneRepo(git, dest)
		},
	})
	root.AddCommand(newSecretsCommand(), newInstallCommand(), newGPGCommand())
	return root
}

func cloneRepo(git *exec.Cmd, dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%s already exists; use the existing checkout or move it aside", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := git.Run(); err != nil {
		return fmt.Errorf("git clone: %w", err)
	}
	return nil
}

func defaultRepo() (string, error) {
	if name := os.Getenv("SUDO_USER"); os.Geteuid() == 0 && name != "" {
		u, err := user.Lookup(name)
		if err != nil {
			return "", fmt.Errorf("find home for sudo user (or pass --repo): %w", err)
		}
		return filepath.Join(u.HomeDir, "sauce.nix"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "sauce.nix"), nil
}

func requireRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("run this command as root (for example, with sudo)")
	}
	return nil
}

func stageFile(target string, data []byte, mode os.FileMode) (string, error) {
	return stageFileFrom(target, mode, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	})
}

// stageFileFrom writes and syncs a temporary file on the destination filesystem.
// The caller is responsible for removing it if it isn't renamed.
func stageFileFrom(target string, mode os.FileMode, write func(*os.File) error) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(target), ".sauce-pilot-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err = f.Chmod(mode); err == nil {
		err = write(f)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func publishFile(target string, data []byte, mode os.FileMode, replace bool) error {
	staged, err := stageFile(target, data, mode)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if replace {
		return os.Rename(staged, target)
	}
	return os.Link(staged, target)
}
