# sauce.pilot

A small Go/Cobra CLI for setting up [codyconfer/sauce.nix](https://github.com/codyconfer/sauce.nix) on an existing NixOS installation. It does not install NixOS, repartition disks, or activate a configuration for you.

## Setup

Use Go 1.22+ and Git. On the target NixOS machine, use Nix 2.26+ with the `nix-command` and `flakes` experimental features enabled.

```sh
go install github.com/codyconfer/sauce.pilot@latest
export PATH="$(go env GOPATH)/bin:$PATH"  # use $GOBIN instead if set
sauce.pilot clone
```

From a local checkout of this CLI, use `go install .` instead. `clone` checks out `codyconfer/sauce.nix` into `~/sauce.nix` and leaves an existing destination alone.

## Select a machine

Run this on the machine you intend to configure. Pass `odin`, `vanir`, or `tyr` (`x86_64-linux` only; Tyr includes the Grafana Labs device-trust module for authorized devices):

```sh
sudo "$(command -v sauce.pilot)" install odin
```

Install uses the invoking user's `~/sauce.nix` under `sudo`; use `--repo /absolute/path/to/sauce.nix` for a different checkout. Use only a trusted checkout: you will build and activate the configuration as root. Keep secrets out of the checkout and `/etc/nixos`; flake sources can be copied into the readable Nix store.

On a standard non-flake install, the command preserves the original `/etc/nixos/configuration.nix` as `/etc/nixos/configuration.local.nix`. The new `configuration.nix` imports both that local file and the selected upstream `nixosModules.<machine>` from `machines/`. The CLI writes a small local flake to supply Sauce and its dependencies. Existing hardware imports, bootloader, storage, accounts, and state version are kept. Make local edits in `configuration.local.nix`. Run `install` again to change the machine without replacing those settings.

If you already manage `/etc/nixos/flake.nix`, the CLI won't take it over. Instead, keep your local configuration and add `sauce.nixosModules.<machine>` to its module list as shown in the [upstream setup guide](https://github.com/codyconfer/sauce.nix#minimal-install-then-profiles).

Before switching, review the hardware, desktop, and login settings. The built-in modules select `codyconfer` as the managed user, and Odin and Vanir include upstream SSH public keys for that user. If this is your own deployment, set `sauce.system.user` in `configuration.local.nix` and override `users.users.<your-user>.openssh.authorizedKeys.keys` with `lib.mkForce [ "<your SSH public key>" ]` after adding `lib` to the module arguments. Verify that only intended keys and accounts have access. Provision the selected machine's secrets, build first, and keep console or recovery access before switching:

```sh
sudo nixos-rebuild build --flake path:/etc/nixos#local
sudo nixos-rebuild switch --flake path:/etc/nixos#local
```

The local flake lock pins the Sauce checkout. After updating a trusted checkout, update the Sauce input with `sudo nix flake update sauce --flake path:/etc/nixos`, then build again. If you use upstream's `sauce` and `update` shell helpers, set `SAUCE_NIX_HOST=local`; they normally target the hostname.

## Provision secrets

Run this on the target machine. For example, for Odin:

```sh
sauce.pilot secrets template setup.env
# Edit setup.env and fill only the entries for odin.
sudo "$(command -v sauce.pilot)" secrets odin setup.env
```

The [template](setup.env.template) documents all the fields. Write values literally, without surrounding quotes or inline comments; everything after the first `=` is the value. The input is never executed as shell code. Keep it private (`chmod 600`) and do not use a symlink or hard link.

| Target | Supported credentials |
| --- | --- |
| `tyr` | Fleet and Kolide enrollment secrets |
| `odin` | Code-server credential (prefer the Argon2 hash), Resilio login and password hash, and Strata API key |
| `vanir` | Resilio login and password hash (stock Vanir does not run code-server) |
| `remote` | Code-server credential for a host using the default devbox path |
| `restic` | Restic password; provider variables are optional |

Fill only the credentials you want to provision. Blank or whitespace-only values are skipped. A destination with no populated fields is left untouched, even with `--replace`. If all fields are blank, nothing is written and the input is kept. Use at most one code-server credential. Services may still need all their credentials to start (for example, Resilio needs both fields).

After rotating Odin's Strata API key, restart `docker-strata.service` so the container reads the new file. For a custom Vanir with code-server enabled at the default path, provision it separately using `remote`.

Any target can include Restic credentials. Backups still need `sauce.system.backup.enable`, a repository, and `sauce.system.backup.environmentFile` if you use provider variables. Files written under `/run/secrets` are cleared on reboot; reprovision them as needed. Outputs are root-owned with mode `0600`. `--replace` replaces an entire destination file, so include every field you want to keep in a shared file such as the Resilio or Restic provider env file. On failure the command doesn't intentionally remove the input, but some destinations may already have been written. On success it unlinks the populated input (not secure erasure) and does not restart any services. Keep your master copy in a password manager.

## Export and import GPG keys

Install GnuPG (`gpg`) and run these commands as your normal user, not with `sudo`. They use your usual keyring (`GNUPGHOME` if set). Get the full fingerprint with `gpg --list-keys --fingerprint`.

```sh
FINGERPRINT=YOUR_FULL_FINGERPRINT
sauce.pilot gpg export "$FINGERPRINT" public.asc
sauce.pilot gpg export "$FINGERPRINT" private.asc --secret
sauce.pilot gpg import private.asc  # imports public or private keys
```

Exports are ASCII-armored, created with mode `0600`, and never overwrite an existing file. Public export is the default. Keep private exports out of Git and the Nix store; move them using encrypted storage. GnuPG may prompt for a passphrase, and private key material held only on a hardware token cannot be backed up this way. Import keeps the source file and does not restore ownertrust.

## Compatibility check

With Nix available, run `SAUCE_PILOT_TEST_REPO=/path/to/trusted/sauce.nix go test -run '^TestNixUpstream$' -v`. The test evaluates the generated configurations and checks their secret paths against the supplied checkout without activating NixOS.
