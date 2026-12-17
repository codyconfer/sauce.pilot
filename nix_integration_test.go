package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// This opt-in test evaluates real Sauce modules without building or activating NixOS.
func TestNixUpstream(t *testing.T) {
	repo := os.Getenv("SAUCE_PILOT_TEST_REPO")
	if repo == "" {
		t.Skip("set SAUCE_PILOT_TEST_REPO to a trusted sauce.nix checkout to run this test")
	}
	repo, err := filepath.Abs(repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("nix"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "configuration.nix"), `{
  imports = [ ./hardware-configuration.nix ];
  boot.loader.grub.enable = false;
  users.users.codyconfer.isNormalUser = true;
  system.stateVersion = "25.11";
}`, 0o644)
	writeFixture(t, filepath.Join(dir, "hardware-configuration.nix"), `{
  fileSystems."/" = { device = "/dev/test-root"; fsType = "ext4"; };
}`, 0o644)

	for _, machine := range []string{"odin", "vanir", "tyr"} {
		t.Run(machine, func(t *testing.T) {
			if _, err := machineSystem(machine, runtime.GOARCH); err != nil {
				t.Skip(err)
			}
			if err := installMachine(dir, repo, machine); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "nix", "--extra-experimental-features", "nix-command flakes",
				"eval", "--json", "path:"+dir+"#nixosConfigurations.local.config",
				"--apply", `config: {
  inherit (config.networking) hostName;
  inherit (config.system) stateVersion;
  rootDevice = config.fileSystems."/".device;
  codeServer = config.systemd.services.code-server.serviceConfig.EnvironmentFile or null;
  resilio = config.systemd.services.resilio.serviceConfig.EnvironmentFile or null;
  fleet = config.systemd.services.orbit.unitConfig.ConditionPathExists or null;
  kolide = config.systemd.services.kolide-launcher.unitConfig.ConditionPathExists or null;
  strata = config.systemd.services.docker-strata.unitConfig.ConditionFileNotEmpty or null;
  restic = config.sauce.system.backup.passwordFile;
  toplevel = config.system.build.toplevel.drvPath;
}`)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			if err != nil {
				t.Fatalf("nix eval: %v\n%s", err, &stderr)
			}
			var got struct {
				HostName, StateVersion, RootDevice, Toplevel       string
				CodeServer, Resilio, Fleet, Kolide, Strata, Restic string
			}
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatalf("decode nix eval output: %v\n%s", err, output)
			}
			if got.HostName != machine || got.StateVersion != "25.11" || got.RootDevice != "/dev/test-root" || got.Toplevel == "" {
				t.Errorf("machine and local settings were not composed correctly: %+v", got)
			}
			values := map[string]string{"RESTIC_PASSWORD": "fixture"}
			if machine == "tyr" {
				values["FLEET_ENROLL_SECRET"], values["KOLIDE_ENROLL_SECRET"] = "fixture", "fixture"
			} else {
				values["RESILIO_WEBUI_LOGIN"], values["RESILIO_WEBUI_PASSWORD_HASH"] = "fixture", "fixture"
				if machine == "odin" {
					values["CODE_SERVER_PASSWORD"], values["STRATA_API_KEY"] = "fixture", "fixture"
				}
			}
			plan, err := secretPlan(machine, values)
			if err != nil {
				t.Fatal(err)
			}
			paths := map[string]bool{}
			for _, file := range plan {
				paths[file.path] = true
			}
			for _, path := range []string{got.CodeServer, got.Resilio, got.Fleet, got.Kolide, got.Strata, got.Restic} {
				if path != "" {
					if !paths[path] {
						t.Errorf("upstream expects %q but the installer does not provision it", path)
					}
					delete(paths, path)
				}
			}
			if len(paths) != 0 {
				t.Errorf("installer provisions files not used upstream: %v", paths)
			}
		})
	}
}
