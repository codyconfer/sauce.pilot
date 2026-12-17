package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Errorf("%s = %q, want %q", path, data, content)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("%s mode = %04o, want %04o", path, got, mode)
	}
}

func runCommand(args ...string) error {
	cmd := newRoot()
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.Execute()
}

func TestCloneCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	remote, home := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture", "--allow-empty"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = remote
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+remote+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", sauceURL)
	if err := runCommand("clone"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "sauce.nix", ".git")); err != nil {
		t.Fatal(err)
	}
	if err := runCommand("clone"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("cloning over an existing destination: %v", err)
	}
}

func TestInstallMachine(t *testing.T) {
	dir, repo := t.TempDir(), t.TempDir()
	config := filepath.Join(dir, "configuration.nix")
	local := filepath.Join(dir, "configuration.local.nix")
	flake := filepath.Join(dir, "flake.nix")
	original := `{ ... }: { imports = [ ./hardware-configuration.nix ]; system.stateVersion = "25.11"; }`
	writeFixture(t, config, original, 0o640)
	writeFixture(t, filepath.Join(repo, "flake.nix"), "{}", 0o644)
	for _, machine := range []string{"vanir", "odin"} {
		writeFixture(t, filepath.Join(repo, "machines", machine+".nix"), "{}", 0o644)
	}
	for _, machine := range []string{"../tyr", "missing"} {
		if err := installMachine(dir, repo, machine); err == nil {
			t.Fatalf("installed invalid or missing machine %q", machine)
		}
		assertFile(t, config, original, 0o640)
	}
	writeFixture(t, flake, "{ # user-managed\n}", 0o644)
	if err := installMachine(dir, repo, "vanir"); err == nil {
		t.Fatal("accepted existing flake")
	}
	assertFile(t, flake, "{ # user-managed\n}", 0o644)
	if err := os.Remove(flake); err != nil {
		t.Fatal(err)
	}
	for _, machine := range []string{"vanir", "vanir", "odin"} {
		if err := installMachine(dir, repo, machine); err != nil {
			t.Fatal(err)
		}
		assertFile(t, config, machineConfig(machine), 0o640)
		assertFile(t, local, original, 0o640)
		data, err := os.ReadFile(flake)
		if err != nil || !strings.Contains(string(data), `path = "`+repo+`"`) || !strings.Contains(string(data), "specialArgs.saucePilot = sauce;") {
			t.Fatalf("unexpected generated flake: %s (%v)", data, err)
		}
	}
	edited := machineConfig("odin") + "# local edit\n"
	writeFixture(t, config, edited, 0o640)
	if err := installMachine(dir, repo, "vanir"); err == nil {
		t.Fatal("accepted locally edited wrapper")
	}
	assertFile(t, config, edited, 0o640)
}

func TestMachineArchitecture(t *testing.T) {
	if _, err := machineSystem("tyr", "arm64"); err == nil {
		t.Fatal("accepted Tyr on ARM64")
	}
	for _, tc := range []struct{ machine, arch, system string }{
		{"tyr", "amd64", "x86_64-linux"},
		{"vanir", "arm64", "aarch64-linux"},
	} {
		if got, err := machineSystem(tc.machine, tc.arch); err != nil || got != tc.system {
			t.Errorf("machineSystem(%q, %q) = %q, %v; want %q", tc.machine, tc.arch, got, err, tc.system)
		}
	}
}

func TestSecretsTemplateCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup.env")
	if err := runCommand("secrets", "template", path); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, string(envTemplate), 0o600)
	if err := runCommand("secrets", "template", path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("template overwrite: %v", err)
	}
	values, _, err := readSecretInput(path)
	if err != nil || len(values) != 0 {
		t.Fatalf("blank template parsing: %v, %v", values, err)
	}
}

func TestSecretPlans(t *testing.T) {
	for _, tc := range []struct {
		host, input string
		want        []secretFile
	}{
		{"tyr", "FLEET_ENROLL_SECRET=a=b # literal\r\nKOLIDE_ENROLL_SECRET=b\r\n", []secretFile{
			{"/var/lib/sauce/secrets/fleet-enroll-secret", "a=b # literal"}, {"/etc/kolide-k2/secret", "b"},
		}},
		{"remote", `CODE_SERVER_PASSWORD=a\b"c`, []secretFile{{"/run/secrets/sauce-code-server.env", `PASSWORD="a\\b\"c"` + "\n"}}},
		{"odin", "CODE_SERVER_HASHED_PASSWORD=$fake$value\nRESILIO_WEBUI_LOGIN=user\nRESILIO_WEBUI_PASSWORD_HASH=hash\nSTRATA_API_KEY=fake-key", []secretFile{
			{"/var/lib/sauce/secrets/code-server.env", "HASHED_PASSWORD=\"$fake$value\"\n"},
			{"/var/lib/sauce/secrets/resilio-webui.env", "RESILIO_WEBUI_LOGIN=\"user\"\nRESILIO_WEBUI_PASSWORD_HASH=\"hash\"\n"},
			{"/var/lib/sauce/secrets/strata-api-key", "fake-key\n"},
		}},
		{"vanir", "CODE_SERVER_PASSWORD=\nSTRATA_API_KEY=\nRESILIO_WEBUI_LOGIN=user\nRESILIO_WEBUI_PASSWORD_HASH=hash", []secretFile{
			{"/var/lib/sauce/secrets/resilio-webui.env", "RESILIO_WEBUI_LOGIN=\"user\"\nRESILIO_WEBUI_PASSWORD_HASH=\"hash\"\n"},
		}},
		{"restic", "RESTIC_PASSWORD=keep\nRESTIC_ENV_Z=z\nRESTIC_ENV_A=a", []secretFile{
			{"/run/secrets/sauce-restic-password", "keep\n"}, {"/run/secrets/sauce-restic.env", "A=\"a\"\nZ=\"z\"\n"},
		}},
		{"tyr", "FLEET_ENROLL_SECRET= keep spaces \nKOLIDE_ENROLL_SECRET=   ", []secretFile{
			{"/var/lib/sauce/secrets/fleet-enroll-secret", " keep spaces "},
		}},
		{"odin", "CODE_SERVER_HASHED_PASSWORD=\nRESILIO_WEBUI_LOGIN=user\nRESILIO_WEBUI_PASSWORD_HASH=", []secretFile{
			{"/var/lib/sauce/secrets/resilio-webui.env", "RESILIO_WEBUI_LOGIN=\"user\"\n"},
		}},
		{"restic", "RESTIC_PASSWORD=\nRESTIC_ENV_TOKEN=a\nRESTIC_ENV_EMPTY=", []secretFile{
			{"/run/secrets/sauce-restic.env", "TOKEN=\"a\"\n"},
		}},
	} {
		t.Run(tc.host, func(t *testing.T) {
			values, err := parseSecrets([]byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			got, err := secretPlan(tc.host, values)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("plan = %#v, %v; want %#v", got, err, tc.want)
			}
		})
	}
	for _, invalid := range []string{"RESTIC_PASSWORD=\nRESTIC_PASSWORD=fake", "UNKNOWN=fake", "RESTIC_ENV_=fake", "RESTIC_PASSWORD=\tfake", "RESTIC_PASSWORD=\xff"} {
		if _, err := parseSecrets([]byte(invalid)); err == nil || strings.Contains(err.Error(), "fake") {
			t.Fatalf("input was accepted or leaked into error: %v", err)
		}
	}
	for _, values := range []map[string]string{
		{"CODE_SERVER_PASSWORD": "a", "CODE_SERVER_HASHED_PASSWORD": "b"},
		{"CODE_SERVER_PASSWORD": "a", "FLEET_ENROLL_SECRET": "b"},
		{"STRATA_API_KEY": "a"},
	} {
		if _, err := secretPlan("remote", values); err == nil {
			t.Fatal("accepted invalid secret combination")
		}
	}
	if _, err := secretPlan("vanir", map[string]string{"CODE_SERVER_PASSWORD": "a"}); err == nil {
		t.Fatal("accepted unused code-server credential on Vanir")
	}
}

func TestInstallSecrets(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "setup.env")
	target := filepath.Join(dir, "run/secrets/sauce-restic-password")
	providerFile := filepath.Join(dir, "run/secrets/sauce-restic.env")
	const input = "RESTIC_PASSWORD=test\nRESTIC_ENV_TOKEN=\n"
	writeFixture(t, source, input, 0o644)
	if _, _, err := readSecretInput(source); err == nil {
		t.Fatal("accepted public input")
	}
	writeFixture(t, source, input, 0o600)
	link := filepath.Join(dir, "linked.env")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readSecretInput(link); err == nil {
		t.Fatal("accepted symlink input")
	}
	values, info, err := readSecretInput(source)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := secretPlan("restic", values)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, target, "previous", 0o600)
	writeFixture(t, providerFile, "TOKEN=\"previous\"\n", 0o600)
	if err := installSecrets(dir, source, info, plan, false); err == nil {
		t.Fatal("overwrote existing destination without --replace")
	}
	assertFile(t, source, input, 0o600)
	assertFile(t, target, "previous", 0o600)
	if err := installSecrets(dir, source, info, plan, true); err != nil {
		t.Fatal(err)
	}
	assertFile(t, target, "test\n", 0o600)
	assertFile(t, providerFile, "TOKEN=\"previous\"\n", 0o600)
	if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source not removed: %v", err)
	}
}

func TestBlankSecretsKeepInput(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "setup.env")
	const input = "RESTIC_PASSWORD=  \nRESTIC_ENV_TOKEN=\n"
	writeFixture(t, source, input, 0o600)
	values, info, err := readSecretInput(source)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := secretPlan("restic", values)
	if err != nil || len(plan) != 0 {
		t.Fatalf("blank input made a plan: %v, %v", plan, err)
	}
	if err := installSecrets(dir, source, info, plan, true); err == nil {
		t.Fatal("reported a successful install with no secrets")
	}
	assertFile(t, source, input, 0o600)
	if _, err := os.Stat(filepath.Join(dir, "run")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blank input created a destination: %v", err)
	}
}
