# jogger

A searchable TUI for the shell aliases in your NixOS and Home Manager config.

You wrote dozens of `shellAliases` months ago and can't remember half of them.
jogger finds them in your `.nix` files, lists each alias with its command and a
description you can write yourself, and lets you pick one by typing a few
letters. The picked command lands on your prompt, ready to run or edit.

```
jogger  12/57  synced: +2 new (gcp, nsu)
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

On every run jogger searches `/etc/nixos` and your home directory (5 levels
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
jogger -sources
```

## Install

Build it with Go (1.24 or newer; it fetches a newer toolchain if `go.mod`
asks for one):

```sh
nix shell nixpkgs#go -c go build -o jogger .
install -Dm755 jogger ~/.local/bin/jogger
```

Then add the shell function for your shell (below) so enter puts the command
on your prompt.

## Shell setup

A program can't type into its parent shell's prompt. So when you press enter,
jogger writes the command to the file given with `-out` and exits, and a small
shell function loads it onto the prompt. Without the function, jogger just
prints the command.

### zsh

```zsh
jogger() {
  local tmp=$(mktemp)
  command jogger -out "$tmp" "$@"
  [[ -s $tmp ]] && print -z -- "$(<$tmp)"
  rm -f "$tmp"
}
```

### bash

bash has no way to pre-fill the next prompt from a function, so this one
shows the command in an editable line; press enter to run it.

```bash
jogger() {
  local tmp cmd
  tmp=$(mktemp)
  command jogger -out "$tmp" "$@"
  if [[ -s $tmp ]]; then
    read -r -e -i "$(<"$tmp")" -p '$ ' cmd && history -s -- "$cmd" && eval -- "$cmd"
  fi
  rm -f "$tmp"
}
```

Or bind it to a key (alt+j here), which drops the command straight onto your
prompt:

```bash
__jogger_widget() {
  local tmp
  tmp=$(mktemp)
  command jogger -out "$tmp" </dev/tty >/dev/tty
  [[ -s $tmp ]] && READLINE_LINE=$(<"$tmp") READLINE_POINT=${#READLINE_LINE}
  rm -f "$tmp"
}
bind -x '"\ej": __jogger_widget'
```

### fish

```fish
function __jogger_widget
    set -l tmp (mktemp)
    command jogger -out $tmp </dev/tty >/dev/tty
    if test -s $tmp
        commandline -r -- (string collect < $tmp)
    end
    rm -f $tmp
    commandline -f repaint
end
bind \ej __jogger_widget
```

### Putting it in your config

Paste the function into the matching init option, for example:

```nix
# NixOS
programs.zsh.interactiveShellInit = ''
  jogger() { ... }
'';

# Home Manager
programs.bash.initExtra = ''
  jogger() { ... }
'';
programs.fish.interactiveShellInit = ''
  function __jogger_widget ... end
  bind \ej __jogger_widget
'';
```

## Descriptions

jogger keeps its list in `~/.config/jogger.toml` and syncs it with your Nix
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
| type             | filter by alias, command, description, shell  |
| ↑ ↓ / ctrl+p n   | move                                          |
| pgup pgdn        | move a page                                   |
| ctrl+home / end  | first / last                                  |
| enter            | put the command on your prompt                |
| ctrl+e           | edit the command (add arguments), enter runs it |
| tab              | show / hide commented-out aliases             |
| esc              | clear the search, or quit                     |
| ctrl+c           | quit                                          |

## Flags

| Flag            | Default                  | Meaning                                         |
| --------------- | ------------------------ | ----------------------------------------------- |
| `-dirs`         | `/etc/nixos,~`           | comma-separated directories to search           |
| `-depth`        | `5`                      | how many directories deep to search             |
| `-nix FILE`     |                          | read this file instead of searching; repeatable |
| `-config FILE`  | `~/.config/jogger.toml`  | where descriptions are kept                     |
| `-out FILE`     |                          | write the picked command here, not stdout       |
| `-sources`      |                          | list the files and alias counts, then exit      |

## Limits

jogger reads Nix files as text; it doesn't evaluate them. Aliases whose
command is a Nix expression (`"${pkgs.eza}/bin/eza"` works, but
`lib.concatStringsSep …` or `''multi-line''` strings don't), alias sets built
with `let` bindings or `//` merges of variables, and configs outside the
searched directories won't show up. For the last case use `-dirs` or `-nix`.
