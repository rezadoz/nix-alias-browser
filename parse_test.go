package main

import (
	"os"
	"path/filepath"
	"testing"
)

// summary is the part of an entry these tests check.
type summary struct{ Name, Command, Shell string }

func summarize(es []entry) []summary {
	out := make([]summary, 0, len(es))
	for _, e := range es {
		out = append(out, summary{e.Name, e.Command, e.Shell})
	}
	return out
}

func checkParse(t *testing.T, src string, want []summary) {
	t.Helper()
	got, _ := parseNix(src, "/cfg/x.nix", "", "", false)
	if g := summarize(got); !equalSummaries(g, want) {
		t.Errorf("got  %+v\nwant %+v", g, want)
	}
}

func equalSummaries(a, b []summary) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseNixNestedOnOneLine(t *testing.T) {
	checkParse(t, `{
  programs.zsh = { shellAliases = {
    ll = "ls -l";
  }; };
  programs.git = { aliases = {
    co = "checkout";
  }; };
}`, []summary{{"ll", "ls -l", "zsh"}, {"git co", "git checkout", ""}})
}

func TestParseNixFishAbbrAttrset(t *testing.T) {
	checkParse(t, `{
  programs.fish.shellAbbrs = {
    gco = {
      expansion = "git checkout";
      position = "anywhere";
    };
    gp = { expansion = "git push"; setCursor = true; };
    l = "ls";
  };
}`, []summary{{"gco", "git checkout", "fish"}, {"gp", "git push", "fish"}, {"l", "ls", "fish"}})
}

func TestParseNixIndentedStrings(t *testing.T) {
	// Shell code in ''…'' (a # in a parameter expansion, an unbalanced
	// brace, alias-like lines) must neither shift the attribute path nor be
	// read as aliases.
	checkParse(t, `{
  programs.zsh = {
    initContent = ''
      echo ''${PWD#$HOME}
      mkcd() {
      ll = "not an alias";
    '';
    shellAliases = {
      z = "zoxide";
    };
  };
  /* environment.shellAliases = { gone = "x"; }; */
  environment.shellAliases = {
    ll = "ls -l";
  };
}`, []summary{{"z", "zoxide", "zsh"}, {"ll", "ls -l", ""}})
}

func TestParseNixPairOnOpeningLine(t *testing.T) {
	checkParse(t, `{
  environment.shellAliases = { ll = "ls -l";
    la = "ls -a";
  };
}`, []summary{{"ll", "ls -l", ""}, {"la", "ls -a", ""}})
}

func TestParseNixImportedFile(t *testing.T) {
	got, _ := parseNix(`{ co = "checkout"; lg = "log"; }`, "/cfg/g.nix", "", "git", true)
	want := []summary{{"git co", "git checkout", ""}, {"git lg", "git log", ""}}
	if g := summarize(got); !equalSummaries(g, want) {
		t.Errorf("one line: got %+v", g)
	}
	got, _ = parseNix("{ pkgs }:\nlet\n  editor = \"nvim\";\nin {\n  v = \"nvim\";\n}\n", "/cfg/a.nix", "zsh", "", true)
	want = []summary{{"v", "nvim", "zsh"}}
	if g := summarize(got); !equalSummaries(g, want) {
		t.Errorf("with let: got %+v", g)
	}
}

func TestWriteIfChangedFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "nix-alias-browser.toml")
	link := filepath.Join(dir, "config", "nix-alias-browser.toml")
	for _, d := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, link); err != nil { // dangling at first
		t.Fatal(err)
	}
	for _, content := range []string{"one\n", "two\n"} {
		if err := writeIfChanged(link, content); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link replaced: %v %v", fi, err)
		}
		if got, _ := os.ReadFile(target); string(got) != content {
			t.Fatalf("target = %q, want %q", got, content)
		}
	}
}
