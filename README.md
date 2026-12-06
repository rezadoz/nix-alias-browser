# nix-alias-browser

A searchable TUI for the shell aliases in your NixOS and Home Manager config,
plus your git and gh aliases.

<img width="1885" height="962" alt="image" src="https://github.com/user-attachments/assets/970d6483-8c26-43a5-bf8e-3416f78061ad" />


You wrote dozens of `shellAliases` months ago and can't remember half of them.
nix-alias-browser finds them in your `.nix` files, lists each alias with its command and a
description you can write yourself, and lets you pick one by typing a few
letters. The picked command lands on your prompt, ready to run or edit.

```
nix-alias-browser  12/57  synced: +2 new (gcp, nsu)
/ git
 ALIAS          COMMAND                         DESCRIPTION
 gst            git status                      Show working tree status
 gcm            git commit -m                   Commit staged changes with an inline message
 gpf            git push --force-with-lease     Force-push, but abort if the remote has …
╭──────────────────────────────────────────────────────────────────────────────╮
│ gst  bash, zsh · /etc/nixos/configuration.nix                                │
│ → git status                                                                 │
│ Show working tree status                                                     │
╰──────────────────────────────────────────────────────────────────────────────╯
enter paste • ctrl+e edit & run • ↑/↓ pgup/pgdn • tab show disabled • esc clear/quit
```

## Where it looks

On every run nix-alias-browser searches `/etc/nixos` and your home directory (5 levels
deep) for `.nix` files that set any of these:

| Option                                 | From         | Shell        |
| -------------------------------------- | ------------ | ------------ |
| `environment.shellAliases`             | NixOS        | all          |
| `programs.bash.shellAliases`           | NixOS / HM   | bash         |
| `programs.zsh.shellAliases`            | NixOS / HM   | zsh          |
| `programs.fish.shellAliases`           | NixOS / HM   | fish         |
| `programs.fish.shellAbbrs`             | Home Manager | fish         |
| `programs.nushell.shellAliases`        | Home Manager | nushell      |
| `home.shellAliases`                    | Home Manager | all          |

Any way of writing these works:

```nix
programs.zsh.shellAliases = { ll = "ls -lah"; };

programs.zsh = {
  shellAliases = lib.mkForce {
    # --- Git ---            <- becomes the category
    gst = "git status";      # becomes the description
    #gp = "git push";        <- commented out: shown with tab
  };
};

programs.zsh.shellAliases.dl = "cd ~/Downloads";

programs.bash.shellAliases = import ./aliases.nix;
```

### git and gh aliases

Git and gh aliases are listed too, as `git co` → `git checkout` and
`gh pv` → `gh pr view`. A shell alias (`lg = "!git log --graph"`) shows the
shell command itself (`git log --graph`). They come from two places:

| Option / file                       | From                  |
| ----------------------------------- | --------------------- |
| `programs.git.aliases`              | Home Manager          |
| `programs.git.settings.alias`       | Home Manager ≥ 25.11  |
| `programs.git.extraConfig.alias`    | Home Manager (older)  |
| `programs.git.config.alias`         | NixOS                 |
| `programs.gh.settings.aliases`      | Home Manager          |
| `git config` `[alias]` section      | system + global git config and their includes |
| `aliases:` in gh's `config.yml`     | `$GH_CONFIG_DIR`, else `~/.config/gh/config.yml` |

The Nix options are read like `shellAliases` above (nested, dotted, `import`,
`# --- headers ---` and trailing comments all work). The config files cover
aliases made with `git config --global alias.…` or `gh alias set`, and the
files Home Manager and NixOS generate; an alias found in both a Nix file and
the file generated from it is listed once, under the Nix file. Repo-local
`.git/config` aliases aren't read. Turn the config-file part off with
`-native=false`.

In your home directory, hidden directories are skipped except `~/.config`,
`~/.dotfiles`, `~/.nixos` and a few other usual config locations; so are
`node_modules`, `target`, `vendor`, `result*` and Nix store links. A config
directory reached by two paths (say `/etc/nixos` symlinked to
`~/nixos-config`) is read once.

If the same alias is defined identically for several shells it shows up once,
labelled with all of them. If definitions differ, the first file found wins
(`/etc/nixos` before your home directory).

Check what it found with:

```sh
nix-alias-browser -sources
```

## Install

With Nix flakes, try it without installing:

```sh
nix run github:rezadoz/nix-alias-browser
```

Or add it to your NixOS / Home Manager flake:

```nix
inputs.nix-alias-browser.url = "github:rezadoz/nix-alias-browser";

# then, in a module that receives `inputs`:
environment.systemPackages = [
  inputs.nix-alias-browser.packages.${pkgs.stdenv.hostPlatform.system}.default
];
# (Home Manager: home.packages = [ ... ];)
```

Or build it with Go (1.24 or newer; it fetches a newer toolchain if `go.mod`
asks for one):

```sh
nix shell nixpkgs#go -c go build -o nix-alias-browser .
install -Dm755 nix-alias-browser ~/.local/bin/nix-alias-browser
```

Then add the shell function for your shell (below) so enter puts the command
on your prompt.

## Shell setup

A program can't type into its parent shell's prompt. So when you press enter,
nix-alias-browser writes the command to the file given with `-out` and exits, and a small
shell function loads it onto the prompt. Without the function, nix-alias-browser just
prints the command.

### zsh

```zsh
nix-alias-browser() {
  local tmp=$(mktemp)
  command nix-alias-browser -out "$tmp" "$@"
  [[ -s $tmp ]] && print -z -- "$(<$tmp)"
  rm -f "$tmp"
}
```

### bash

bash has no way to pre-fill the next prompt from a function, so this one
shows the command in an editable line; press enter to run it.

```bash
nix-alias-browser() {
  local tmp cmd
  tmp=$(mktemp)
  command nix-alias-browser -out "$tmp" "$@"
  if [[ -s $tmp ]]; then
    read -r -e -i "$(<"$tmp")" -p '$ ' cmd && history -s -- "$cmd" && eval -- "$cmd"
  fi
  rm -f "$tmp"
}
```

Or bind it to a key (alt+j here), which drops the command straight onto your
prompt:

```bash
__nix_alias_browser_widget() {
  local tmp
  tmp=$(mktemp)
  command nix-alias-browser -out "$tmp" </dev/tty >/dev/tty
  [[ -s $tmp ]] && READLINE_LINE=$(<"$tmp") READLINE_POINT=${#READLINE_LINE}
  rm -f "$tmp"
}
bind -x '"\ej": __nix_alias_browser_widget'
```

### fish

```fish
function __nix_alias_browser_widget
    set -l tmp (mktemp)
    command nix-alias-browser -out $tmp </dev/tty >/dev/tty
    if test -s $tmp
        commandline -r -- (string collect < $tmp)
    end
    rm -f $tmp
    commandline -f repaint
end
bind \ej __nix_alias_browser_widget
```

### Putting it in your config

Paste the function into the matching init option, for example:

```nix
# NixOS
programs.zsh.interactiveShellInit = ''
  nix-alias-browser() { ... }
'';

# Home Manager
programs.bash.initExtra = ''
  nix-alias-browser() { ... }
'';
programs.fish.interactiveShellInit = ''
  function __nix_alias_browser_widget ... end
  bind \ej __nix_alias_browser_widget
'';
```

Inside a Nix `''…''` string, `${` starts a Nix interpolation, so escape every
shell `${` as `''${`. In the bash widget above that's
`READLINE_POINT=''${#READLINE_LINE}`; without it the rebuild fails with an
evaluation error.

## Descriptions

nix-alias-browser keeps its list in `~/.config/nix-alias-browser.toml` and syncs it with your Nix
files every time it starts. Edit the `description` lines there; everything
else is overwritten from the Nix files.

```toml
[[alias]]
name        = "gst"
command     = "git status"
description = "Show working tree status"
category    = "Git"
shell       = "bash, zsh"
source      = "/etc/nixos/configuration.nix"
```

A new alias starts with its trailing `# comment` from the Nix file as its
description, or a built-in one for common names (`ll`, `gst`, `nrs`, …), or
nothing.

## Keys

| Key              | Action                                        |
| ---------------- | --------------------------------------------- |
| type             | filter by alias, command, description, shell (or `git`/`gh`) |
| ↑ ↓ / ctrl+p n   | move                                          |
| pgup pgdn        | move a page                                   |
| ctrl+home / end  | first / last                                  |
| enter            | put the command on your prompt                |
| ctrl+e           | edit the command (add arguments), enter runs it |
| tab              | show / hide commented-out aliases             |
| esc              | clear the search, or quit                     |
| ctrl+c           | quit                                          |

## Flags

| Flag           | Default                            | Meaning                                         |
| -------------- | ---------------------------------- | ----------------------------------------------- |
| `-dirs`        | `/etc/nixos,~`                     | comma-separated directories to search           |
| `-depth`       | `5`                                | how many directories deep to search             |
| `-nix FILE`    |                                    | read this file instead of searching; repeatable |
| `-native`      | `true`                             | also read git's and gh's own alias config       |
| `-config FILE` | `~/.config/nix-alias-browser.toml` | where descriptions are kept                     |
| `-out FILE`    |                                    | write the picked command here, not stdout       |
| `-sources`     |                                    | list the files and alias counts, then exit      |
| `-version`     |                                    | print the version and exit                      |

## Limits

nix-alias-browser reads Nix files as text; it doesn't evaluate them. Aliases whose
command is a Nix expression (`"${pkgs.eza}/bin/eza"` works, but
`lib.concatStringsSep …` or `''multi-line''` strings don't), alias sets built
with `let` bindings or `//` merges of variables, and configs outside the
searched directories won't show up. For the last case use `-dirs` or `-nix`.

## Upgrading from jogger

This project used to be called jogger. On first run, an existing
`~/.config/jogger.toml` is moved to `~/.config/nix-alias-browser.toml`, so your
descriptions carry over. Update your shell function to the new name.

## License

MIT. See [LICENSE](LICENSE).
