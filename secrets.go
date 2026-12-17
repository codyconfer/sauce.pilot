package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

//go:embed setup.env.template
var envTemplate []byte

const resticPrefix = "RESTIC_ENV_"

var envKey = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

var secretKeys = map[string]bool{
	"FLEET_ENROLL_SECRET": true, "KOLIDE_ENROLL_SECRET": true,
	"CODE_SERVER_HASHED_PASSWORD": true, "CODE_SERVER_PASSWORD": true,
	"RESILIO_WEBUI_LOGIN": true, "RESILIO_WEBUI_PASSWORD_HASH": true,
	"STRATA_API_KEY": true, "RESTIC_PASSWORD": true,
}

func newSecretsCommand() *cobra.Command {
	var replace bool
	cmd := &cobra.Command{
		Use:   "secrets <host> <setup.env>",
		Short: "Provision runtime secrets and unlink the populated input on success",
		Long:  "Provision only populated secrets on this machine for tyr, odin, vanir, remote, or restic. No services are started or restarted.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			values, info, err := readSecretInput(args[1])
			if err != nil {
				return err
			}
			files, err := secretPlan(args[0], values)
			if err != nil {
				return err
			}
			if err := installSecrets("/", args[1], info, files, replace); err != nil {
				return err
			}
			for _, file := range files {
				fmt.Fprintln(cmd.OutOrStdout(), "Installed", file.path)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed the populated input file. No services were started or restarted.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&replace, "replace", false, "allow replacing existing regular destination files")
	cmd.AddCommand(&cobra.Command{
		Use:   "template [file]",
		Short: "Create a blank mode-0600 setup.env without overwriting any file",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "setup.env"
			if len(args) == 1 {
				path = args[0]
			}
			if err := publishFile(path, envTemplate, 0o600, false); err != nil {
				return fmt.Errorf("create template %s: %w", path, err)
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Created", path)
			return nil
		},
	})
	return cmd
}

func readSecretInput(path string) (map[string]string, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || stat.Nlink != 1 {
		return nil, nil, errors.New("input must be a private regular file (chmod 600), not a link")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	values, err := parseSecrets(data)
	return values, info, err
}

func parseSecrets(data []byte) (map[string]string, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("input is not valid UTF-8")
	}
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(data))
	values := make(map[string]string)
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, assigned := strings.Cut(line, "=")
		provider, prefixed := strings.CutPrefix(key, resticPrefix)
		if !assigned || !envKey.MatchString(key) || !(secretKeys[key] || prefixed && envKey.MatchString(provider)) {
			return nil, fmt.Errorf("unknown or malformed assignment on line %d", i+1)
		}
		if _, exists := values[key]; exists {
			return nil, fmt.Errorf("duplicate assignment on line %d", i+1)
		}
		if strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 }) {
			return nil, fmt.Errorf("control character in value on line %d", i+1)
		}
		values[key] = value
	}
	for key, value := range values {
		if strings.TrimSpace(value) == "" {
			delete(values, key)
		}
	}
	return values, nil
}

type secretFile struct{ path, content string }

func systemdLine(key, value string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return key + `="` + escape.Replace(value) + "\"\n"
}

func secretPlan(host string, values map[string]string) ([]secretFile, error) {
	var files []secretFile
	used := make(map[string]bool)
	add := func(path string, keys []string, prefix, suffix string, systemd bool) {
		var content strings.Builder
		for _, key := range keys {
			value := values[key]
			if value == "" {
				continue
			}
			used[key] = true
			if systemd {
				content.WriteString(systemdLine(strings.TrimPrefix(key, prefix), value))
			} else {
				content.WriteString(value)
			}
		}
		if content.Len() > 0 {
			files = append(files, secretFile{path, content.String() + suffix})
		}
	}

	const persistent = "/var/lib/sauce/secrets/"
	switch host {
	case "tyr":
		add(persistent+"fleet-enroll-secret", []string{"FLEET_ENROLL_SECRET"}, "", "", false)
		add("/etc/kolide-k2/secret", []string{"KOLIDE_ENROLL_SECRET"}, "", "", false)
	case "odin", "vanir", "remote":
		if host != "vanir" {
			const hash, password = "CODE_SERVER_HASHED_PASSWORD", "CODE_SERVER_PASSWORD"
			if values[hash] != "" && values[password] != "" {
				return nil, fmt.Errorf("set at most one of %s or %s", hash, password)
			}
			path := persistent + "code-server.env"
			if host == "remote" {
				path = "/run/secrets/sauce-code-server.env"
			}
			add(path, []string{hash, password}, "CODE_SERVER_", "", true)
		}
		if host != "remote" {
			add(persistent+"resilio-webui.env", []string{"RESILIO_WEBUI_LOGIN", "RESILIO_WEBUI_PASSWORD_HASH"}, "", "", true)
		}
		if host == "odin" {
			add(persistent+"strata-api-key", []string{"STRATA_API_KEY"}, "", "\n", false)
		}
	case "restic":
	default:
		return nil, errors.New("unknown secrets host; choose tyr, odin, vanir, remote, or restic")
	}

	var providers []string
	for key := range values {
		if strings.HasPrefix(key, resticPrefix) {
			providers = append(providers, key)
		}
	}
	sort.Strings(providers)
	add("/run/secrets/sauce-restic-password", []string{"RESTIC_PASSWORD"}, "", "\n", false)
	add("/run/secrets/sauce-restic.env", providers, resticPrefix, "", true)
	if len(values) != len(used) {
		return nil, errors.New("input contains credentials not used by this host; use a separate copy per host")
	}
	return files, nil
}

func installSecrets(root, source string, inputInfo os.FileInfo, files []secretFile, replace bool) error {
	if len(files) == 0 {
		return errors.New("no populated secrets; no files were written and the input was kept")
	}
	type stagedFile struct{ target, temp string }
	var staged []stagedFile
	defer func() {
		for _, file := range staged {
			_ = os.Remove(file.temp)
		}
	}()

	// Check every existing destination before publishing any files.
	for _, file := range files {
		target := filepath.Join(root, file.path)
		info, err := os.Lstat(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if os.SameFile(inputInfo, info) {
			return errors.New("the input cannot also be a destination")
		}
		if !replace || !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite %s; use --replace for regular files", target)
		}
	}
	for _, file := range files {
		target := filepath.Join(root, file.path)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		temp, err := stageFile(target, []byte(file.content), 0o600)
		if err != nil {
			return err
		}
		staged = append(staged, stagedFile{target, temp})
	}
	for _, file := range staged {
		var err error
		if replace {
			err = os.Rename(file.temp, file.target)
		} else {
			err = os.Link(file.temp, file.target)
		}
		if err != nil {
			return err
		}
	}
	current, err := os.Lstat(source)
	if err != nil || !os.SameFile(inputInfo, current) {
		return errors.New("input changed during provisioning; it was not removed")
	}
	if err := os.Remove(source); err != nil {
		return fmt.Errorf("secrets were written, but could not unlink the input: %w", err)
	}
	return nil
}
