package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGPGKeyRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	source, destination := newTestKeyring(t), newTestKeyring(t)
	t.Setenv("GNUPGHOME", source)
	runTestGPG(t, "--pinentry-mode", "loopback", "--passphrase", "", "--quick-generate-key", "Fixture <fixture@example.invalid>", "ed25519", "sign", "0")
	var fingerprint string
	for _, line := range strings.Split(runTestGPG(t, "--with-colons", "--list-keys"), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) > 9 && fields[0] == "fpr" {
			fingerprint = fields[9]
			break
		}
	}
	if !gpgFingerprint.MatchString(fingerprint) {
		t.Fatal("failed to get the fingerprint of the fixture key")
	}

	dir := t.TempDir()
	public, private := filepath.Join(dir, "public.asc"), filepath.Join(dir, "private.asc")
	for _, tc := range []struct {
		path, armor string
		flags       []string
	}{
		{public, "PUBLIC", nil},
		{private, "PRIVATE", []string{"--secret"}},
	} {
		if err := runCommand(append([]string{"gpg", "export", fingerprint, tc.path}, tc.flags...)...); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(data), "-----BEGIN PGP "+tc.armor+" KEY BLOCK-----") {
			t.Fatalf("expected %s armored key", tc.armor)
		}
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("key export mode = %04o, want 0600", got)
		}
	}
	if err := runCommand("gpg", "export", fingerprint, public); !errors.Is(err, os.ErrExist) {
		t.Fatalf("export to an existing file: %v", err)
	}
	missing := filepath.Join(dir, "missing.asc")
	if err := runCommand("gpg", "export", strings.Repeat("0", 40), missing); err == nil {
		t.Fatal("export of an unknown key reported success")
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("export of an unknown key left a destination: %v", err)
	}

	t.Setenv("GNUPGHOME", destination)
	if err := runCommand("gpg", "import", public); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runTestGPG(t, "--with-colons", "--list-keys"), fingerprint) {
		t.Fatal("public key was not imported")
	}
	if strings.Contains(runTestGPG(t, "--with-colons", "--list-secret-keys"), fingerprint) {
		t.Fatal("public export unexpectedly contained private material")
	}
	if err := runCommand("gpg", "import", private); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runTestGPG(t, "--with-colons", "--list-secret-keys"), fingerprint) {
		t.Fatal("private key was not imported")
	}
}

func newTestKeyring(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if path, err := exec.LookPath("gpgconf"); err == nil {
		t.Cleanup(func() {
			_ = exec.Command(path, "--homedir", home, "--kill", "gpg-agent").Run()
		})
	}
	return home
}

func runTestGPG(t *testing.T, args ...string) string {
	t.Helper()
	output, err := exec.Command("gpg", append([]string{"--batch"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("gpg %v: %v\n%s", args, err, output)
	}
	return string(output)
}
