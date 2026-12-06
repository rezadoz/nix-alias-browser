package main

import (
	"reflect"
	"testing"
)

func TestParseNixGitAndGh(t *testing.T) {
	src := `{ lib, ... }:
{
  programs.git = {
    enable = true;
    aliases = {
      # --- Branches ---
      co = "checkout";  # switch branches
      lg = "!git log --oneline --graph";
      #st = "status";
    };
  };
  programs.git.settings.alias.ci = "commit";
  programs.git.config = { alias = { br = "branch"; }; };
  programs.gh = {
    enable = true;
    settings = {
      git_protocol = "ssh";
      aliases = lib.mkForce {
        pv = "pr view";
      };
    };
  };
  programs.zsh.shellAliases.ll = "ls -l";
  # not git or gh: must be ignored
  services.postfix.aliases = { root = "me"; };
  programs.jujutsu.settings.aliases = { l = "log"; };
}
`
	got, imports := parseNix(src, "/cfg/home.nix", "", "", false)
	if len(imports) != 0 {
		t.Fatalf("imports = %v", imports)
	}
	want := []entry{
		{Name: "git co", Command: "git checkout", Description: "switch branches", Category: "Branches", Kind: "git", Source: "/cfg/home.nix"},
		{Name: "git lg", Command: "git log --oneline --graph", Category: "Branches", Kind: "git", Source: "/cfg/home.nix"},
		{Name: "git st", Command: "git status", Category: "Branches", Kind: "git", Disabled: true, Source: "/cfg/home.nix"},
		{Name: "git ci", Command: "git commit", Category: "git aliases", Kind: "git", Source: "/cfg/home.nix"},
		{Name: "git br", Command: "git branch", Category: "git aliases", Kind: "git", Source: "/cfg/home.nix"},
		{Name: "gh pv", Command: "gh pr view", Category: "gh aliases", Kind: "gh", Source: "/cfg/home.nix"},
		{Name: "ll", Command: "ls -l", Shell: "zsh", Source: "/cfg/home.nix"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseNix:\n got  %+v\n want %+v", got, want)
	}
}

func TestParseNixGitImport(t *testing.T) {
	_, imports := parseNix(`{ programs.git.aliases = import ./git-aliases.nix; }`, "/cfg/home.nix", "", "", false)
	want := []nixImport{{path: "/cfg/git-aliases.nix", tool: "git"}}
	if !reflect.DeepEqual(imports, want) {
		t.Fatalf("imports = %+v, want %+v", imports, want)
	}
	got, _ := parseNix("{\n  co = \"checkout\";\n}\n", "/cfg/git-aliases.nix", "", "git", true)
	if len(got) != 1 || got[0].Name != "git co" || got[0].Command != "git checkout" {
		t.Errorf("imported set: %+v", got)
	}
}

func TestMentionsAliases(t *testing.T) {
	for src, want := range map[string]bool{
		`programs.git.aliases = {`:         true,
		`programs.gh.settings.aliases = {`: true,
		`services.postfix.aliases = {`:     false,
		`environment.shellAliases = {`:     true,
	} {
		if got := mentionsAliases(src); got != want {
			t.Errorf("mentionsAliases(%q) = %v", src, got)
		}
	}
}

func TestParseGitConfigOutput(t *testing.T) {
	out := "file:/etc/gitconfig\x00alias.co\ncheckout\x00" +
		"file:/home/u/.gitconfig\x00alias.lg\n!git log --graph\x00" +
		"file:/home/u/.gitconfig\x00alias.co\nswitch\x00" +
		"file:/home/u/.gitconfig\x00alias.flag\x00"
	got := parseGitConfigOutput([]byte(out))
	want := []entry{
		{Name: "git co", Command: "git switch", Category: "git aliases", Kind: "git", Source: "/home/u/.gitconfig"},
		{Name: "git lg", Command: "git log --graph", Category: "git aliases", Kind: "git", Source: "/home/u/.gitconfig"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseGhAliases(t *testing.T) {
	src := `version: 1
git_protocol: https
# Aliases allow you to create nicknames for gh commands
aliases:
    co: pr checkout
    pv: pr view # inline comment
    igrep: '!gh issue list --label="$1" | grep "$2"'
    dq: "issue list --search \"is:open\""
    'quoted key': repo view
    ml: |-
        issue list
        --limit 5

    after: pr list
pager:
`
	got := parseGhAliases(src)
	want := [][2]string{
		{"co", "pr checkout"},
		{"pv", "pr view"},
		{"igrep", `!gh issue list --label="$1" | grep "$2"`},
		{"dq", `issue list --search "is:open"`},
		{"quoted key", "repo view"},
		{"ml", "issue list\n--limit 5"},
		{"after", "pr list"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := parseGhAliases("aliases: {}\n"); got != nil {
		t.Errorf("empty flow map: %q", got)
	}
	// Home Manager (pkgs.formats.yaml) style, 2-space indent.
	hm := "aliases:\n  co: pr checkout\ngit_protocol: ssh\n"
	if got := parseGhAliases(hm); !reflect.DeepEqual(got, [][2]string{{"co", "pr checkout"}}) {
		t.Errorf("hm: %q", got)
	}
}
