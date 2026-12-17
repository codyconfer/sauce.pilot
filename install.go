package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
)

func newInstallCommand() *cobra.Command {
	var repo string
	cmd := &cobra.Command{
		Use:   "install <machine>",
		Short: "Select a sauce.nix machine in /etc/nixos/configuration.nix",
		Long:  "Select a machine (tyr, odin, or vanir), keeping the original system config. Does not rebuild or switch NixOS.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			path := repo
			if path == "" {
				var err error
				path, err = defaultRepo()
				if err != nil {
					return err
				}
			}
			if err := installMachine("/etc/nixos", path, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Selected %s. Local settings are in /etc/nixos/configuration.local.nix.\n", args[0])
			fmt.Fprintln(cmd.OutOrStdout(), "Review the configuration, provision any required secrets, then build with:")
			fmt.Fprintln(cmd.OutOrStdout(), "  sudo nixos-rebuild build --flake path:/etc/nixos#local")
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "absolute path to the trusted sauce.nix checkout (default: ~/sauce.nix for the invoking user)")
	return cmd
}

const configHeader = "# Managed by sauce.pilot. Edit configuration.local.nix for machine-local settings.\n"

var machineName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func machineConfig(machine string) string {
	return configHeader + fmt.Sprintf(`{ saucePilot, ... }:
{
  imports = [ ./configuration.local.nix saucePilot.nixosModules.%s ];
}
`, machine)
}

func localFlake(repo, system string) string {
	// Nix double-quoted strings additionally require escaping interpolation.
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `${`, `\${`)
	return fmt.Sprintf(`# Managed by sauce.pilot.
{
  inputs.sauce = { type = "path"; path = "%s"; };
  inputs.nixpkgs.follows = "sauce/nixpkgs";

  outputs = { nixpkgs, sauce, ... }: {
    nixosConfigurations.local = nixpkgs.lib.nixosSystem {
      system = "%s";
      specialArgs.saucePilot = sauce;
      modules = [ ./configuration.nix ];
    };
  };
}
`, escape.Replace(repo), system)
}

func installMachine(dir, repo, machine string) error {
	if !machineName.MatchString(machine) {
		return errors.New("invalid machine name; expected a name from sauce.nix/machines")
	}
	if !filepath.IsAbs(repo) || strings.ContainsAny(repo, "\r\n") {
		return errors.New("--repo must be an absolute path without newlines")
	}
	repo = filepath.Clean(repo)
	for _, path := range []string{"flake.nix", filepath.Join("machines", machine+".nix")} {
		if _, err := regularFile(filepath.Join(repo, path)); err != nil {
			return fmt.Errorf("missing or invalid sauce.nix checkout or machine %q: %w", machine, err)
		}
	}
	system, err := machineSystem(machine, runtime.GOARCH)
	if err != nil {
		return err
	}

	configPath := filepath.Join(dir, "configuration.nix")
	localPath := filepath.Join(dir, "configuration.local.nix")
	flakePath := filepath.Join(dir, "flake.nix")
	info, err := regularFile(configPath)
	if err != nil {
		return err
	}
	config, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	newConfig := machineConfig(machine)
	newFlake := localFlake(repo, system)

	if strings.HasPrefix(string(config), configHeader) {
		// Only replace a wrapper whose exact shape we recognize.
		_, suffix, found := strings.Cut(string(config), "saucePilot.nixosModules.")
		oldMachine, _, _ := strings.Cut(suffix, " ")
		if !found || !machineName.MatchString(oldMachine) || string(config) != machineConfig(oldMachine) {
			return fmt.Errorf("refusing to overwrite an edited %s", configPath)
		}
		if _, err := regularFile(localPath); err != nil {
			return err
		}
		if _, err := regularFile(flakePath); err != nil {
			return err
		}
		flake, err := os.ReadFile(flakePath)
		if err != nil {
			return err
		}
		if string(flake) != newFlake {
			return fmt.Errorf("%s has changed or points to a different checkout; update it manually", flakePath)
		}
		if string(config) == newConfig {
			return nil
		}
		return publishFile(configPath, []byte(newConfig), info.Mode().Perm(), true)
	}

	for _, path := range []string{localPath, flakePath, filepath.Join(dir, "flake.lock")} {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("refusing to overwrite or take over %s; see the README for existing flakes", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	// Keep the original bytes, permissions, and relative imports in the same directory.
	if err := os.Link(configPath, localPath); err != nil {
		return err
	}
	if err := publishFile(flakePath, []byte(newFlake), 0o644, false); err != nil {
		return errors.Join(err, os.Remove(localPath))
	}
	if err := publishFile(configPath, []byte(newConfig), info.Mode().Perm(), true); err != nil {
		return errors.Join(err, os.Remove(flakePath), os.Remove(localPath))
	}
	return nil
}

func machineSystem(machine, arch string) (string, error) {
	switch arch {
	case "amd64":
		return "x86_64-linux", nil
	case "arm64":
		if machine == "tyr" {
			return "", errors.New("tyr requires x86_64-linux for Fleet Orbit")
		}
		return "aarch64-linux", nil
	default:
		return "", fmt.Errorf("unsupported NixOS architecture %s", arch)
	}
}

func regularFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return info, nil
}
