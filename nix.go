package main

// Finding Nix files and pulling shell aliases out of them.
//
// nix-alias-browser doesn't evaluate Nix. It scans .nix files for the attribute sets that
// NixOS and Home Manager use for shell aliases and abbreviations:
//
//	environment.shellAliases            (NixOS, all shells)
//	programs.{bash,zsh,fish}.shellAliases (NixOS)
//	home.shellAliases                   (Home Manager, all shells)
//	programs.{bash,zsh,fish,nushell}.shellAliases (Home Manager)
//	programs.fish.shellAbbrs            (Home Manager)
//
// in any of the usual spellings: nested (`programs.zsh = { shellAliases = {`),
// dotted (`programs.zsh.shellAliases = {`), wrapped (`lib.mkForce {`,
// `common // {`), one-per-line (`shellAliases.ll = "ls -l";`), or imported
// from another file (`shellAliases = import ./aliases.nix;`).

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// Discovery
// ---------------------------------------------------------------------------

const maxNixFileSize = 1 << 20 // skip anything over 1 MiB; it's not a config

// Directories never worth descending into.
var skipDirs = map[string]bool{
	"node_modules": true, "target": true, "vendor": true, "dist": true,
	"build": true, "__pycache__": true, "venv": true,
	"go":    true, // GOPATH: thousands of files, no shell config
	"Steam": true, "snap": true,
}

// Hidden directories that commonly hold Nix configs. Every other dot-directory
// (.cache, .local, .git, .cargo, …) is skipped.
var allowHidden = map[string]bool{
	".config": true, ".dotfiles": true, ".nixos": true, ".nix": true,
	".nixpkgs": true, ".nix-config": true, ".home-manager": true,
	"home-manager": true, "nixpkgs": true,
}

// expandHome turns a leading "~" into the user's home directory.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// discoverNixFiles walks each root (up to maxDepth directories deep) and
// returns the .nix files that mention shellAliases or shellAbbrs. Roots are
// searched in order and files within a root are sorted, so the result is
// stable between runs. A file reachable through several paths (e.g. /etc/nixos
// symlinked to ~/nixos-config) is returned once, under the first path found.
func discoverNixFiles(roots []string, maxDepth int) []string {
	seen := map[string]bool{}
	var out []string

	for _, root := range roots {
		root = expandHome(root)
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue // missing or unreadable root: nothing to do
		}
		var found []string
		filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir // permission denied etc.
				}
				return nil
			}
			rel, _ := filepath.Rel(real, path)
			depth := 0
			if rel != "." {
				depth = strings.Count(rel, string(filepath.Separator)) + 1
			}

			if d.IsDir() {
				if path == real {
					return nil
				}
				name := d.Name()
				if skipDirs[name] || strings.HasPrefix(name, "result") ||
					(strings.HasPrefix(name, ".") && !allowHidden[name]) ||
					depth > maxDepth {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".nix") {
				return nil
			}
			// Follow file symlinks (but not into the Nix store, which is
			// read-only build output, not something the user edits).
			target, err := filepath.EvalSymlinks(path)
			if err != nil || strings.HasPrefix(target, "/nix/store/") {
				return nil
			}
			info, err := os.Stat(target)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxNixFileSize {
				return nil
			}
			if seen[target] {
				return nil
			}
			src, err := os.ReadFile(target)
			if err != nil || !mentionsAliases(string(src)) {
				return nil
			}
			seen[target] = true
			// Report the path under the root the user gave, not the resolved one.
			if r, err := filepath.Rel(real, path); err == nil {
				path = filepath.Join(root, r)
			}
			found = append(found, path)
			return nil
		})
		sort.Strings(found)
		out = append(out, found...)
	}
	return out
}

func mentionsAliases(src string) bool {
	return strings.Contains(src, "shellAliases") || strings.Contains(src, "shellAbbrs")
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

var (
	// `shellAliases = {`, `programs.zsh.shellAliases = lib.mkForce {`,
	// `shellAbbrs = common // {`. Group 1: everything before the keyword.
	blockStartRe = regexp.MustCompile(`^(.*?)\b(?:shellAliases|shellAbbrs)\s*=[^{\n;]*\{`)
	// `programs.zsh.shellAliases.ll = "ls -l";`  /  `shellAliases."..." = "cd ..";`
	//  1: prefix  2: leading '#'  3: quoted name  4: bare name  5: value  6: comment
	dottedRe = regexp.MustCompile(
		`^\s*(#\s*)?(.*?)\b(?:shellAliases|shellAbbrs)\.(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;\s*(?:#\s*(.*?))?\s*$`)
	// `ll = "ls -l";` anywhere in a line, for one-line blocks
	//  1: quoted name  2: bare name  3: value
	inlinePairRe = regexp.MustCompile(`(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;`)
	// `shellAliases = import ./aliases.nix;`  1: prefix  2: path
	importRe = regexp.MustCompile(`^(.*?)\b(?:shellAliases|shellAbbrs)\s*=\s*import\s+(\.{1,2}/[^\s;]+)\s*;`)
	// `programs.zsh = {`, `zsh = lib.mkIf cfg.enable {`, `"programs" = {`
	attrOpenRe = regexp.MustCompile(`^\s*("[^"]+"|[A-Za-z_][\w'.-]*)\s*=`)
	// `# --- Git ---`
	headerRe = regexp.MustCompile(`^\s*#\s*-{2,}\s*(.*?)\s*-{2,}\s*$`)
	// `  gcm = "git commit -m";`  /  `  ".." = "cd ..";`  /  `  #nrs = "...";  # note`
	//  1: leading '#' (disabled)  2: quoted name  3: bare name  4: value  5: trailing comment
	aliasRe = regexp.MustCompile(
		`^\s*(#\s*)?(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;\s*(?:#\s*(.*?))?\s*$`)
	strLitRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// Shells nix-alias-browser knows by name, as they appear in option paths.
var knownShells = map[string]string{
	"bash": "bash", "zsh": "zsh", "fish": "fish",
	"nushell": "nushell", "xonsh": "xonsh", "ion": "ion",
}

// shellFor picks the shell an alias block belongs to from the attribute path
// leading up to it (outermost first). The innermost shell name wins; with none
// (environment.shellAliases, home.shellAliases) the alias applies to every
// shell and "" is returned. Abbreviations are a fish feature.
func shellFor(path []string, abbr bool) string {
	for i := len(path) - 1; i >= 0; i-- {
		for _, part := range strings.Split(strings.Trim(path[i], `"`), ".") {
			if s, ok := knownShells[strings.Trim(part, `"`)]; ok {
				return s
			}
		}
	}
	if abbr {
		return "fish"
	}
	return ""
}

// braceDelta returns (#{ - #}) on a line, ignoring string contents and comments.
func braceDelta(line string) int {
	line = strLitRe.ReplaceAllString(line, `""`)
	if i := strings.Index(line, "#"); i >= 0 {
		line = line[:i]
	}
	return strings.Count(line, "{") - strings.Count(line, "}")
}

func nixUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// nixImport is an alias set that lives in another file
// (`shellAliases = import ./aliases.nix;`).
type nixImport struct {
	path  string
	shell string
}

// parseNix extracts aliases (active and commented-out) from every
// shellAliases/shellAbbrs block in src. With whole set, src is itself an alias
// set (a file pulled in with `import`) and every line is considered.
func parseNix(src, source, wholeShell string, whole bool) ([]entry, []nixImport) {
	type frame struct {
		name  string
		level int // depth of the frame's contents
	}
	var (
		stack    []frame
		depth    int
		inBlock  = whole
		blockEnd = -1 // block is over once depth drops to this
		shell    = wholeShell
		category string
		out      []entry
		imports  []nixImport
	)
	path := func(extra string) []string {
		p := make([]string, 0, len(stack)+1)
		for _, f := range stack {
			p = append(p, f.name)
		}
		return append(p, extra)
	}
	add := func(e entry) {
		e.Shell, e.Source = shell, source
		out = append(out, e)
	}

	for _, line := range strings.Split(src, "\n") {
		delta := braceDelta(line)
		before := depth

		switch {
		case inBlock:
			if m := headerRe.FindStringSubmatch(line); m != nil {
				category = m[1]
			} else if m := aliasRe.FindStringSubmatch(line); m != nil {
				name := m[2]
				if name == "" {
					name = m[3]
				}
				add(entry{
					Name:        name,
					Command:     nixUnescape(m[4]),
					Description: strings.TrimSpace(m[5]),
					Category:    category,
					Disabled:    strings.TrimSpace(m[1]) != "",
				})
			}

		default:
			trimmed := strings.TrimSpace(line)
			if m := blockStartRe.FindStringSubmatch(line); m != nil && !strings.HasPrefix(trimmed, "#") {
				shell = shellFor(path(m[1]), strings.Contains(line, "shellAbbrs"))
				if delta > 0 {
					// The block's own brace is the last one opened on this line
					// (`programs.zsh = { shellAliases = {` opens two).
					inBlock, blockEnd, category = true, before+delta-1, ""
				} else {
					// One-line block: `home.shellAliases = { hm = "…"; };`
					rest := line[len(m[0]):]
					for _, p := range inlinePairRe.FindAllStringSubmatch(rest, -1) {
						name := p[1]
						if name == "" {
							name = p[2]
						}
						add(entry{Name: name, Command: nixUnescape(p[3])})
					}
				}
			} else if m := dottedRe.FindStringSubmatch(line); m != nil {
				name := m[3]
				if name == "" {
					name = m[4]
				}
				shell = shellFor(path(m[2]), strings.Contains(line, "shellAbbrs"))
				add(entry{
					Name:        name,
					Command:     nixUnescape(m[5]),
					Description: strings.TrimSpace(m[6]),
					Disabled:    strings.TrimSpace(m[1]) != "",
				})
			} else if m := importRe.FindStringSubmatch(line); m != nil && !strings.HasPrefix(trimmed, "#") {
				imports = append(imports, nixImport{
					path:  filepath.Join(filepath.Dir(source), m[2]),
					shell: shellFor(path(m[1]), strings.Contains(line, "shellAbbrs")),
				})
			}
		}

		// Track the attribute path (programs → zsh → …) for shellFor.
		if delta > 0 && !inBlock {
			if m := attrOpenRe.FindStringSubmatch(line); m != nil {
				stack = append(stack, frame{name: m[1], level: before + 1})
			}
		}
		depth += delta
		for len(stack) > 0 && stack[len(stack)-1].level > depth {
			stack = stack[:len(stack)-1]
		}
		if inBlock && !whole && depth <= blockEnd {
			inBlock = false
		}
	}
	return out, imports
}

// collectAliases parses every file (and anything they import) and merges the
// results by alias name. The same alias defined identically for several
// shells becomes one entry listing all of them; otherwise the first file wins,
// except that an active definition beats a commented-out one.
func collectAliases(files []string) ([]entry, []string, error) {
	var (
		out     []entry
		index   = map[string]int{}
		parsed  = map[string]bool{}
		used    []string
		lastErr error
	)

	merge := func(e entry) {
		i, dup := index[e.Name]
		if !dup {
			index[e.Name] = len(out)
			out = append(out, e)
			return
		}
		cur := &out[i]
		switch {
		case cur.Disabled && !e.Disabled:
			*cur = e
		case cur.Command == e.Command && cur.Disabled == e.Disabled:
			cur.Shell = mergeShells(cur.Shell, e.Shell)
		}
	}

	type job struct {
		path, shell string
		whole       bool
	}
	queue := make([]job, 0, len(files))
	for _, f := range files {
		queue = append(queue, job{path: f})
	}
	for len(queue) > 0 {
		j := queue[0]
		queue = queue[1:]
		key := j.path
		if real, err := filepath.EvalSymlinks(j.path); err == nil {
			key = real
		}
		if parsed[key] {
			continue
		}
		parsed[key] = true

		src, err := os.ReadFile(j.path)
		if err != nil {
			lastErr = err
			continue
		}
		entries, imports := parseNix(string(src), j.path, j.shell, j.whole)
		for _, e := range entries {
			merge(e)
		}
		if len(entries) > 0 {
			used = append(used, j.path)
		}
		for _, im := range imports {
			queue = append(queue, job{path: im.path, shell: im.shell, whole: true})
		}
	}
	return out, used, lastErr
}

// mergeShells combines two shell lists ("" means every shell).
func mergeShells(a, b string) string {
	if a == "" || b == "" {
		return ""
	}
	set := map[string]bool{}
	for _, s := range strings.Split(a+", "+b, ", ") {
		set[s] = true
	}
	list := make([]string, 0, len(set))
	for s := range set {
		list = append(list, s)
	}
	sort.Strings(list)
	return strings.Join(list, ", ")
}
