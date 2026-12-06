package main

// git and gh aliases.
//
// Besides shell aliases, nix-alias-browser lists the aliases git and gh keep
// in their own config: whatever `git config` reports under [alias] (system,
// global and included files, including ones Home Manager or NixOS generated)
// and the `aliases:` section of gh's config.yml. The same sets declared in Nix
// (programs.git.aliases, programs.gh.settings.aliases, …) are parsed in nix.go;
// both end up as entries built by toolEntry.
//
// A git alias `co = checkout` becomes the entry "git co" → "git checkout"; a
// shell alias `lg = !git log --graph` becomes "git lg" → "git log --graph".
// gh aliases work the same way.

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// toolCategory is the category given to git/gh aliases whose Nix file doesn't
// put them under a `# --- header ---`.
var toolCategory = map[string]string{"git": "git aliases", "gh": "gh aliases"}

// toolEntry turns e, read as alias name → definition for tool ("git" or
// "gh"), into the entry shown in the list: "git co" → "git checkout". A
// definition starting with "!" is a shell command run as is, so the command is
// that, without the "!".
func toolEntry(tool string, e entry) entry {
	e.Kind = tool
	e.Shell = ""
	e.Name = tool + " " + e.Name
	if rest, ok := strings.CutPrefix(e.Command, "!"); ok {
		e.Command = strings.TrimSpace(rest)
	} else {
		e.Command = tool + " " + e.Command
	}
	if e.Category == "" {
		e.Category = toolCategory[tool]
	}
	return e
}

// nativeAliases reads git's and gh's own alias configuration. Either tool
// being absent or unconfigured just means no entries from it.
func nativeAliases() []entry {
	return append(gitConfigAliases(), ghConfigAliases()...)
}

// ---------------------------------------------------------------------------
// git
// ---------------------------------------------------------------------------

// gitConfigAliases asks git for every alias.* key it can see from outside a
// repository (system and global config plus their includes). When an alias
// is set in several files the last one wins, as it does for git.
func gitConfigAliases() []entry {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gitPath, "config", "--null", "--show-origin", "--get-regexp", `^alias\.`)
	cmd.Dir = "/" // not inside any repository, so no repo-local aliases
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil // exit 1 means no aliases; anything else, nothing to show
	}
	return parseGitConfigOutput(out)
}

// parseGitConfigOutput reads `git config --null --show-origin --get-regexp`
// output: "file:<path>\0alias.<name>\n<value>\0", repeated.
func parseGitConfigOutput(out []byte) []entry {
	fields := bytes.Split(out, []byte{0})
	var list []entry
	index := map[string]int{}
	for i := 0; i+1 < len(fields); i += 2 {
		origin := string(fields[i])
		key, value, ok := strings.Cut(string(fields[i+1]), "\n")
		if !ok {
			continue // `[alias] foo` with no value
		}
		name, ok := strings.CutPrefix(key, "alias.")
		if !ok || name == "" {
			continue
		}
		origin = strings.TrimPrefix(origin, "file:")
		if origin == "" || strings.HasPrefix(origin, "command line:") {
			origin = "git config"
		}
		e := toolEntry("git", entry{Name: name, Command: value, Source: origin})
		if i, dup := index[e.Name]; dup {
			list[i] = e
			continue
		}
		index[e.Name] = len(list)
		list = append(list, e)
	}
	return list
}

// ---------------------------------------------------------------------------
// gh
// ---------------------------------------------------------------------------

// ghConfigPath finds gh's config.yml the way gh does on Unix.
func ghConfigPath() string {
	if d := os.Getenv("GH_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "config.yml")
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "gh", "config.yml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gh", "config.yml")
}

func ghConfigAliases() []entry {
	path := ghConfigPath()
	if path == "" {
		return nil
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var list []entry
	for _, kv := range parseGhAliases(string(src)) {
		list = append(list, toolEntry("gh", entry{Name: kv[0], Command: kv[1], Source: path}))
	}
	return list
}

// parseGhAliases pulls the top-level `aliases:` mapping out of gh's
// config.yml. It understands the YAML gh (and Home Manager) write: plain,
// 'single'- and "double"-quoted values and |/> block scalars. That's enough
// for a flat map of strings without pulling in a YAML library.
func parseGhAliases(src string) [][2]string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	start := -1
	for i, l := range lines {
		if k, rest, ok := yamlKey(l); ok && indentOf(l) == 0 && k == "aliases" {
			if rest = stripYAMLComment(rest); rest != "" {
				return nil // `aliases: {}` or a flow mapping: nothing we read
			}
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil
	}

	var out [][2]string
	child := -1
	for i := start; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := indentOf(l)
		if ind == 0 {
			break // next top-level key
		}
		if child < 0 {
			child = ind
		}
		if ind != child {
			continue
		}
		name, rest, ok := yamlKey(l)
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		var value string
		if rest != "" && (rest[0] == '|' || rest[0] == '>') {
			var body []string
			blockIndent := -1
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) == "" {
					body = append(body, "")
					i++
					continue
				}
				ni := indentOf(next)
				if ni <= child {
					break
				}
				if blockIndent < 0 {
					blockIndent = ni
				}
				body = append(body, next[min(blockIndent, ni):])
				i++
			}
			sep := "\n"
			if rest[0] == '>' {
				sep = " "
			}
			value = strings.TrimRight(strings.Join(body, sep), "\n ")
		} else {
			value = yamlScalar(rest)
		}
		if name != "" && value != "" {
			out = append(out, [2]string{name, value})
		}
	}
	return out
}

func indentOf(l string) int {
	return len(l) - len(strings.TrimLeft(l, " \t"))
}

// yamlKey splits `  key: rest` (key optionally quoted) into key and rest.
func yamlKey(l string) (key, rest string, ok bool) {
	t := strings.TrimLeft(l, " \t")
	if t == "" || t[0] == '#' || t[0] == '-' {
		return "", "", false
	}
	if t[0] == '\'' || t[0] == '"' {
		end := quotedEnd(t)
		if end < 0 {
			return "", "", false
		}
		key = yamlScalar(t[:end+1])
		t = t[end+1:]
		after, found := strings.CutPrefix(strings.TrimLeft(t, " "), ":")
		return key, after, found
	}
	if i := strings.Index(t, ": "); i >= 0 {
		return t[:i], t[i+2:], true
	}
	if strings.HasSuffix(t, ":") {
		return t[:len(t)-1], "", true
	}
	return "", "", false
}

// quotedEnd returns the index of the quote closing the string s starts with,
// or -1.
func quotedEnd(s string) int {
	q := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case q == '"' && s[i] == '\\':
			i++
		case s[i] == q:
			if q == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				i++ // '' is an escaped '
				continue
			}
			return i
		}
	}
	return -1
}

func stripYAMLComment(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "#") {
		return ""
	}
	if i := strings.Index(s, " #"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// yamlScalar decodes a one-line YAML scalar.
func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	switch s[0] {
	case '\'':
		if end := quotedEnd(s); end > 0 {
			return strings.ReplaceAll(s[1:end], "''", "'")
		}
	case '"':
		if end := quotedEnd(s); end > 0 {
			if u, err := strconv.Unquote(s[:end+1]); err == nil {
				return u
			}
			return s[1:end]
		}
	}
	return stripYAMLComment(s)
}
