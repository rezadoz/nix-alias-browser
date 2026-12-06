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
// plus the alias sets of git and gh:
//
//	programs.git.aliases                (Home Manager)
//	programs.git.settings.alias         (Home Manager ≥ 25.11)
//	programs.git.extraConfig.alias      (Home Manager, older)
//	programs.git.config.alias           (NixOS)
//	programs.gh.settings.aliases        (Home Manager)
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
	"slices"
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
	return strings.Contains(src, "shellAliases") || strings.Contains(src, "shellAbbrs") ||
		(strings.Contains(src, "alias") && toolWordRe.MatchString(src))
}

// ---------------------------------------------------------------------------
// Parsing
// ---------------------------------------------------------------------------

var (
	// `shellAliases = {`, `programs.zsh.shellAliases = lib.mkForce {`,
	// `shellAbbrs = common // {`, `programs.git.aliases = {`.
	// Group 1: everything before the keyword  2: the keyword.
	blockStartRe = regexp.MustCompile(`^(.*?)\b(` + aliasKeys + `)\s*=[^{\n;]*\{`)
	// `programs.zsh.shellAliases.ll = "ls -l";`  /  `shellAliases."..." = "cd ..";`
	//  1: leading '#'  2: prefix  3: keyword  4: quoted name  5: bare name  6: value  7: comment
	dottedRe = regexp.MustCompile(
		`^\s*(#\s*)?(.*?)\b(` + aliasKeys + `)\.(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;\s*(?:#\s*(.*?))?\s*$`)
	// `ll = "ls -l";` anywhere in a line, for one-line blocks
	//  1: quoted name  2: bare name  3: value
	inlinePairRe = regexp.MustCompile(`(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;`)
	// `shellAliases = import ./aliases.nix;`  1: prefix  2: keyword  3: path
	importRe = regexp.MustCompile(`^(.*?)\b(` + aliasKeys + `)\s*=\s*import\s+(\.{1,2}/[^\s;]+)\s*;`)
	// `programs.zsh = {`, `zsh = lib.mkIf cfg.enable {`, `"programs" = {`
	attrOpenRe = regexp.MustCompile(`^\s*("[^"]+"|[A-Za-z_][\w'.-]*)\s*=`)
	// `# --- Git ---`
	headerRe = regexp.MustCompile(`^\s*#\s*-{2,}\s*(.*?)\s*-{2,}\s*$`)
	// `  gcm = "git commit -m";`  /  `  ".." = "cd ..";`  /  `  #nrs = "...";  # note`
	//  1: leading '#' (disabled)  2: quoted name  3: bare name  4: value  5: trailing comment
	aliasRe = regexp.MustCompile(
		`^\s*(#\s*)?(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*"((?:[^"\\]|\\.)*)"\s*;\s*(?:#\s*(.*?))?\s*$`)
	// `gco = {` inside an abbreviation block: Home Manager's attribute-set form
	// of a fish abbreviation (`gco = { expansion = "git checkout"; … };`).
	//  1: leading '#'  2: quoted name  3: bare name  4: rest of the line
	nestedOpenRe = regexp.MustCompile(`^\s*(#\s*)?(?:"([^"]+)"|([A-Za-z_][A-Za-z0-9_'-]*))\s*=\s*\{(.*)$`)
	// `expansion = "git checkout";`  1: value
	expansionRe = regexp.MustCompile(`\bexpansion\s*=\s*"((?:[^"\\]|\\.)*)"`)
	// Attribute names in the text before an alias keyword
	// (`programs.zsh = { ` → programs, zsh), after dropping string values.
	attrTokenRe = regexp.MustCompile(`"[^"]*"|[A-Za-z_][\w'-]*`)
	strValueRe  = regexp.MustCompile(`=\s*"(?:[^"\\]|\\.)*"`)
	// Cheap pre-filter for files that might configure git or gh.
	toolWordRe = regexp.MustCompile(`\b(?:git|gh)\b`)
)

// Attribute names that can hold an alias set. "aliases" and "alias" only
// count under git or gh (see aliasTarget); they mean too many other things.
const aliasKeys = `shellAliases|shellAbbrs|aliases|alias`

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

// toolFor returns "git" or "gh" if the attribute path (outermost first) runs
// through one of them (`programs.git`, `programs.gh.settings`, …), innermost
// first, or "" if it doesn't.
func toolFor(path []string) string {
	for i := len(path) - 1; i >= 0; i-- {
		parts := strings.Split(strings.Trim(path[i], `"`), ".")
		for j := len(parts) - 1; j >= 0; j-- {
			switch p := strings.Trim(parts[j], `"`); p {
			case "git", "gh":
				return p
			}
		}
	}
	return ""
}

// aliasTarget decides what an alias set named keyword at the given attribute
// path is: shell aliases (tool "", shell as from shellFor), git or gh aliases
// (tool "git"/"gh"), or nothing nix-alias-browser knows (ok false), such as
// `aliases` under some unrelated service.
func aliasTarget(path []string, keyword string) (shell, tool string, ok bool) {
	switch keyword {
	case "shellAliases":
		return shellFor(path, false), "", true
	case "shellAbbrs":
		return shellFor(path, true), "", true
	}
	switch tool = toolFor(path); {
	case tool == "git": // programs.git.aliases, …settings.alias, …config.alias
		return "", tool, true
	case tool == "gh" && keyword == "aliases": // programs.gh.settings.aliases
		return "", tool, true
	}
	return "", "", false
}

// nixScanner counts braces line by line, skipping string contents (double-
// quoted and indented strings, both of which can span lines) and comments
// (# and /* … */). Shell code in an indented string, such as a parameter
// expansion with # in it or a function's opening brace, must not count.
type nixScanner struct {
	inStr      bool // inside "…"
	inIndented bool // inside ''…''
	inComment  bool // inside /* … */
}

// open reports whether the scanner is inside a string or comment, so the
// next line doesn't start as Nix code.
func (s *nixScanner) open() bool { return s.inStr || s.inIndented || s.inComment }

// delta returns (#{ - #}) on line, outside strings and comments.
func (s *nixScanner) delta(line string) int {
	n := 0
	at := func(i int, c byte) bool { return i < len(line) && line[i] == c }
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.inComment:
			if c == '*' && at(i+1, '/') {
				s.inComment = false
				i++
			}
		case s.inStr:
			switch c {
			case '\\':
				i++
			case '"':
				s.inStr = false
			}
		case s.inIndented:
			if c == '\'' && at(i+1, '\'') {
				if at(i+2, '\'') || at(i+2, '$') || at(i+2, '\\') {
					i += 2 // ''' ''$ ''\ are escapes, not the end
				} else {
					s.inIndented = false
					i++
				}
			}
		default:
			switch {
			case c == '#':
				return n
			case c == '"':
				s.inStr = true
			case c == '\'' && at(i+1, '\''):
				s.inIndented = true
				i++
			case c == '/' && at(i+1, '*'):
				s.inComment = true
				i++
			case c == '{':
				n++
			case c == '}':
				n--
			}
		}
	}
	return n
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
	tool  string
}

// parseNix extracts aliases (active and commented-out) from every
// shellAliases/shellAbbrs block (and git/gh alias block) in src. With whole
// set, src is itself an alias set (a file pulled in with `import`) for
// wholeShell or wholeTool, and every line of its outermost attribute set is
// considered.
func parseNix(src, source, wholeShell, wholeTool string, whole bool) ([]entry, []nixImport) {
	type frame struct {
		name  string
		level int // depth of the frame's contents
	}
	var (
		sc       nixScanner
		stack    []frame
		depth    int
		inBlock  = whole
		blockEnd = -1 // block is over once depth drops to this
		shell    = wholeShell
		tool     = wholeTool
		category string
		pending  *entry // `gco = {` seen in the block; waiting for its expansion
		out      []entry
		imports  []nixImport
	)
	if whole {
		// The aliases are the outermost set's attributes (depth 1), not
		// `let` bindings (depth 0) or anything nested deeper.
		blockEnd = 0
	}
	path := func(extra string) []string {
		p := make([]string, 0, len(stack)+2)
		for _, f := range stack {
			p = append(p, f.name)
		}
		// `programs.zsh = { ` → programs, zsh
		return append(p, attrTokenRe.FindAllString(strValueRe.ReplaceAllString(extra, ""), -1)...)
	}
	add := func(e entry) {
		e.Shell, e.Source = shell, source
		if tool != "" {
			e = toolEntry(tool, e)
		}
		out = append(out, e)
	}
	// pairs adds the `name = "command";` pairs written on one line.
	pairs := func(rest string) {
		for _, p := range inlinePairRe.FindAllStringSubmatch(rest, -1) {
			name := p[1]
			if name == "" {
				name = p[2]
			}
			add(entry{Name: name, Command: nixUnescape(p[3]), Category: category})
		}
	}

	for _, line := range strings.Split(src, "\n") {
		inString := sc.open() // line starts inside a string or comment
		delta := sc.delta(line)
		before := depth

		switch {
		case inString, strings.HasPrefix(strings.TrimSpace(line), "/*"):
			// Text of an ''…'' string (shell code in initExtra, say) or a
			// block comment: not Nix.

		case inBlock && before == blockEnd+2 && pending != nil:
			// Inside `gco = { … };`
			if m := expansionRe.FindStringSubmatch(line); m != nil {
				pending.Command = nixUnescape(m[1])
				add(*pending)
				pending = nil
			}

		case inBlock && before == blockEnd+1:
			// Only the block's own attributes are aliases; anything nested
			// deeper is part of one of them.
			pending = nil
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
			} else if m := nestedOpenRe.FindStringSubmatch(line); m != nil && delta >= 0 {
				name := m[2]
				if name == "" {
					name = m[3]
				}
				e := entry{Name: name, Category: category, Disabled: strings.TrimSpace(m[1]) != ""}
				if x := expansionRe.FindStringSubmatch(m[4]); x != nil {
					// One line: `gco = { expansion = "git checkout"; };`
					e.Command = nixUnescape(x[1])
					add(e)
				} else if delta > 0 {
					pending = &e
				}
			}

		case whole && before == 0 && delta == 0 && strings.Contains(line, "{"):
			// An imported set on one line: `{ co = "checkout"; lg = "log"; }`
			pairs(line)

		case inBlock:
			// Deeper inside the block, in something other than `gco = {`,
			// or outside the set in an imported file.

		default:
			trimmed := strings.TrimSpace(line)
			comment := strings.HasPrefix(trimmed, "#")
			var (
				bm, dm, im []string
				bok, dok   bool
				bShell     string
				bTool      string
			)
			if bm = blockStartRe.FindStringSubmatch(line); bm != nil && !comment {
				bShell, bTool, bok = aliasTarget(path(bm[1]), bm[2])
			} else if dm = dottedRe.FindStringSubmatch(line); dm != nil {
				bShell, bTool, dok = aliasTarget(path(dm[2]), dm[3])
			} else if im = importRe.FindStringSubmatch(line); im != nil && !comment {
				if s, t, ok := aliasTarget(path(im[1]), im[2]); ok {
					imports = append(imports, nixImport{
						path:  filepath.Join(filepath.Dir(source), im[3]),
						shell: s,
						tool:  t,
					})
				}
			}
			switch {
			case bok:
				m := bm
				shell, tool = bShell, bTool
				rest := line[len(m[0]):]
				category, pending = "", nil
				if delta > 0 {
					// The block's own brace is the last one opened on this line
					// (`programs.zsh = { shellAliases = {` opens two).
					inBlock, blockEnd = true, before+delta-1
					// Pairs after the brace: `shellAliases = { ll = "ls -l";`
					if !strings.Contains(rest, "{") {
						pairs(rest)
					}
				} else {
					// One-line block: `home.shellAliases = { hm = "…"; };`
					pairs(rest)
				}
			case dok:
				m := dm
				name := m[4]
				if name == "" {
					name = m[5]
				}
				shell, tool = bShell, bTool
				add(entry{
					Name:        name,
					Command:     nixUnescape(m[6]),
					Description: strings.TrimSpace(m[7]),
					Disabled:    strings.TrimSpace(m[1]) != "",
				})
			}
		}

		// Track the attribute path (programs → zsh → …) for shellFor.
		if delta > 0 && !inBlock && !inString {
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

// collectAliases parses every file (and anything they import), then adds the
// extra entries (git's and gh's own aliases, see native.go), and merges the
// results by alias name. The same alias defined identically for several
// shells becomes one entry listing all of them; otherwise the first file wins,
// except that an active definition beats a commented-out one. Nix files come
// first, so an alias declared in Nix and also present in the config file Nix
// generated from it is reported under the Nix file.
func collectAliases(files []string, extra []entry) ([]entry, []string, error) {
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
		path, shell, tool string
		whole             bool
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
		entries, imports := parseNix(string(src), j.path, j.shell, j.tool, j.whole)
		for _, e := range entries {
			merge(e)
		}
		if len(entries) > 0 {
			used = append(used, j.path)
		}
		for _, im := range imports {
			queue = append(queue, job{path: im.path, shell: im.shell, tool: im.tool, whole: true})
		}
	}

	for _, e := range extra {
		merge(e)
		if !slices.Contains(used, e.Source) {
			used = append(used, e.Source)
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
