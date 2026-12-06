// nix-alias-browser: a searchable, navigable TUI for the shell aliases in your NixOS /
// Home Manager config.
//
// nix-alias-browser searches /etc/nixos and your home directory for .nix files that set
// shellAliases (NixOS or Home Manager, for bash, zsh, fish, nushell, … or all
// shells via environment/home.shellAliases) or fish shellAbbrs, plus git and gh
// aliases, both those declared in Nix (programs.git.aliases,
// programs.gh.settings.aliases, …) and those in git's and gh's own config
// files. The aliases are mirrored into ~/.config/nix-alias-browser.toml, where you can write your own
// descriptions. New aliases are picked up automatically on every run.
//
//	go run .
//
// Flags:
//
//	-dirs    comma-separated directories to search (default /etc/nixos,~)
//	-depth   how many directories deep to search each one (default 5)
//	-nix     a specific Nix file to read; repeatable; turns off searching
//	-native  also read git's and gh's own alias config (default true)
//	-config  path to the alias/description file (default ~/.config/nix-alias-browser.toml)
//	-out     file to write the picked command to (default: print it on stdout)
//	-sources list the Nix files nix-alias-browser would read, then exit
//	-version print the version and exit
//
// Keys: type to search • ↑/↓ PgUp/PgDn move • enter paste into the shell •
// ctrl+e edit command first (e.g. to add arguments), then run • tab show/hide
// commented-out aliases • esc clear search / quit • ctrl+c quit.
//
// Pasting: a program can't type into its parent shell's prompt, so on enter
// nix-alias-browser writes the command to -out and exits. A small shell function (see
// README.md for bash, zsh and fish) passes a temp file as -out and loads its
// contents into the next prompt, ready to run (enter) or edit.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
	"github.com/charmbracelet/bubbles/table"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// ---------------------------------------------------------------------------
// Data
// ---------------------------------------------------------------------------

type entry struct {
	Name        string `toml:"name"`
	Command     string `toml:"command"`
	Description string `toml:"description"`
	Category    string `toml:"category"`
	Disabled    bool   `toml:"disabled"` // commented out in the Nix file
	Shell       string `toml:"shell"`    // "zsh", "bash, zsh", … or "" for every shell
	Kind        string `toml:"kind"`     // "" for a shell alias, "git" or "gh" for theirs
	Source      string `toml:"source"`   // the Nix file it came from
}

type storeFile struct {
	Alias []entry `toml:"alias"`
}

// Descriptions used to seed brand-new entries that have none yet. Aliases not
// listed here start with an empty description for you to fill in.
var defaultDescriptions = map[string]string{
	"nrs":    "Rebuild, upgrade inputs, and switch to the new config",
	"nrt":    "Build and activate the config without making it the boot default",
	"nrb":    "Build the config and set it as the next boot default (no live switch)",
	"cfg":    "Open the NixOS config directory in your editor",
	"ns":     "Search nixpkgs (stable) for a package",
	"nsp":    "Drop into a temporary shell with the given package(s)",
	"nsu":    "Search nixpkgs-unstable for a package",
	"ngc":    "Delete old generations and garbage-collect the Nix store",
	"nlo":    "List packages installed in your Nix profile",
	"g":      "Shorthand for git",
	"ga":     "Stage specific files",
	"gaa":    "Stage all changes (new, modified, deleted)",
	"gc":     "Commit staged changes (opens editor)",
	"gcm":    "Commit staged changes with an inline message",
	"gca":    "Amend the previous commit",
	"gco":    "Switch branches or restore files",
	"gcb":    "Create and switch to a new branch",
	"gd":     "Show unstaged changes",
	"gds":    "Show staged changes",
	"gl":     "Compact commit graph for the current branch",
	"gla":    "Compact commit graph across all branches",
	"gp":     "Push commits to the remote",
	"gpf":    "Force-push, but abort if the remote has commits you haven't seen",
	"gpl":    "Fetch and merge from the remote",
	"gst":    "Show working tree status",
	"gstash": "Stash uncommitted changes",
	"gpop":   "Reapply the most recent stash and drop it",
	"gr":     "List remotes with their URLs",
	"grb":    "Rebase the current branch onto another",
	"gri":    "Interactive rebase (reorder, squash, edit commits)",
	"grs":    "Discard working tree changes to a file",
	"grss":   "Unstage a file, keeping its changes",
	"gcp":    "Apply a specific commit onto the current branch",
	"..":     "Go up one directory",
	"...":    "Go up two directories",
	"....":   "Go up three directories",
	"ll":     "Long listing, all files, human-readable sizes",
	"la":     "List all files except . and ..",
	"l":      "Columnar listing with type indicators (/ * @)",
	"mkdir":  "Create directories, including missing parents",
	"cp":     "Copy, prompting before overwrite, with verbose output",
	"mv":     "Move/rename, prompting before overwrite, with verbose output",
	"rm":     "Remove, prompting for each file, with verbose output",
	"df":     "Disk free space, human-readable",
	"du":     "Summarized size of a path, human-readable",
	"free":   "Memory usage, human-readable",
	"grep":   "grep with colored matches",
	"p":      "Launch Python 3",
	"vi":     "Open Neovim",
	"vim":    "Open Neovim",
	"v":      "Open Neovim",
	"y":      "Open the yazi terminal file manager",
	"yz":     "Open the yazi terminal file manager",
	"zshrc":  "Edit your zsh config",
	"vimrc":  "Edit your Neovim config",
}

// ---------------------------------------------------------------------------
// nix-alias-browser.toml storage + sync
// ---------------------------------------------------------------------------

func defaultConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	path := filepath.Join(dir, "nix-alias-browser.toml")
	// Carry over descriptions written before the rename from jogger.
	old := filepath.Join(dir, "jogger.toml")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(old); err == nil {
			_ = os.Rename(old, path)
		}
	}
	return path
}

func readStore(path string) ([]entry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sf storeFile
	if _, err := toml.Decode(string(data), &sf); err != nil {
		return nil, err
	}
	return sf.Alias, nil
}

func tomlStr(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func renderStore(entries []entry, sources []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# nix-alias-browser alias list\n#\n")
	b.WriteString("# Synced every time nix-alias-browser runs from:\n")
	for _, s := range sources {
		fmt.Fprintf(&b, "#   %s\n", s)
	}
	b.WriteString("#\n# Edit `description` freely. Every other field is overwritten from the\n")
	b.WriteString("# Nix files, and comments added here are not preserved.\n")

	last := "\x00"
	for _, e := range entries {
		if e.Category != last {
			label := e.Category
			if label == "" {
				label = "Uncategorized"
			}
			fmt.Fprintf(&b, "\n# ---------- %s ----------\n", label)
			last = e.Category
		}
		b.WriteString("\n[[alias]]\n")
		fmt.Fprintf(&b, "name        = %s\n", tomlStr(e.Name))
		fmt.Fprintf(&b, "command     = %s\n", tomlStr(e.Command))
		fmt.Fprintf(&b, "description = %s\n", tomlStr(e.Description))
		fmt.Fprintf(&b, "category    = %s\n", tomlStr(e.Category))
		if e.Shell != "" {
			fmt.Fprintf(&b, "shell       = %s\n", tomlStr(e.Shell))
		}
		if e.Kind != "" {
			fmt.Fprintf(&b, "kind        = %s\n", tomlStr(e.Kind))
		}
		fmt.Fprintf(&b, "source      = %s\n", tomlStr(e.Source))
		if e.Disabled {
			b.WriteString("disabled    = true\n")
		}
	}
	return b.String()
}

// writeIfChanged replaces path's contents with content, atomically. A symlink
// at path (into a dotfiles repo, say) is followed and the file it points to is
// written, rather than the link being replaced by a plain file. A link into
// the Nix store fails to write instead of being clobbered.
func writeIfChanged(path, content string) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if link, err := os.Readlink(path); err == nil {
		// A dangling link: create the file it points to.
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		path = link
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type syncStats struct {
	added   []string
	removed int
	updated int
}

// syncEntries treats the Nix file as the source of truth for everything except
// descriptions, which are kept from the stored file.
func syncEntries(parsed, stored []entry) ([]entry, syncStats) {
	old := make(map[string]entry, len(stored))
	for _, s := range stored {
		old[s.Name] = s
	}
	seen := make(map[string]bool, len(parsed))
	var st syncStats
	out := make([]entry, 0, len(parsed))

	for _, p := range parsed {
		seen[p.Name] = true
		if s, ok := old[p.Name]; ok {
			if s.Command != p.Command || s.Category != p.Category || s.Disabled != p.Disabled || s.Shell != p.Shell || s.Kind != p.Kind {
				st.updated++
			}
			if strings.TrimSpace(s.Description) != "" {
				p.Description = s.Description
			}
		} else {
			st.added = append(st.added, p.Name)
			if p.Description == "" {
				p.Description = defaultDescriptions[p.Name]
			}
		}
		out = append(out, p)
	}
	for _, s := range stored {
		if !seen[s.Name] {
			st.removed++
		}
	}
	return out, st
}

// load reads the Nix files, adds native (git/gh) aliases, merges them with
// nix-alias-browser.toml, and writes the result back if anything changed.
// where describes what was searched, for messages. It returns the entries to
// display and a status message for the header.
func load(files []string, native []entry, where, cfgPath string) (entries []entry, msg string, isErr bool) {
	stored, storeErr := readStore(cfgPath)
	created := storeErr == nil && len(stored) == 0

	if len(files) == 0 && len(native) == 0 {
		return stored, fmt.Sprintf("no Nix files with shellAliases found in %s — showing saved list", where), true
	}
	parsed, sources, readErr := collectAliases(files, native)
	if len(parsed) == 0 {
		if readErr != nil {
			return stored, fmt.Sprintf("%v — showing saved list", readErr), true
		}
		return stored, fmt.Sprintf("no aliases found in %s — showing saved list", where), true
	}

	merged, st := syncEntries(parsed, stored)

	if storeErr != nil {
		return merged, fmt.Sprintf("%s is invalid (%v) — not overwriting it", cfgPath, firstLine(storeErr.Error())), true
	}
	if err := writeIfChanged(cfgPath, renderStore(merged, sources)); err != nil {
		return merged, fmt.Sprintf("couldn't write %s: %v", cfgPath, err), true
	}

	switch {
	case created:
		msg = fmt.Sprintf("created %s with %d aliases", cfgPath, len(merged))
	case len(st.added) > 0 || st.removed > 0 || st.updated > 0:
		var parts []string
		if n := len(st.added); n > 0 {
			names := st.added
			suffix := ""
			if n > 5 {
				names, suffix = names[:5], ", …"
			}
			parts = append(parts, fmt.Sprintf("+%d new (%s%s)", n, strings.Join(names, ", "), suffix))
		}
		if st.updated > 0 {
			parts = append(parts, fmt.Sprintf("%d updated", st.updated))
		}
		if st.removed > 0 {
			parts = append(parts, fmt.Sprintf("%d removed", st.removed))
		}
		msg = "synced: " + strings.Join(parts, ", ")
	}
	return merged, msg, false
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ---------------------------------------------------------------------------
// Styles
// ---------------------------------------------------------------------------

var (
	accent = lipgloss.Color("212")
	muted  = lipgloss.Color("241")
	subtle = lipgloss.Color("245")

	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	countStyle  = lipgloss.NewStyle().Foreground(muted)
	statusStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	helpStyle   = lipgloss.NewStyle().Foreground(muted)
	detailBox   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(muted).Padding(0, 1)
	detailName  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	detailCmd   = lipgloss.NewStyle().Foreground(lipgloss.Color("86"))
	detailDesc  = lipgloss.NewStyle().Foreground(subtle)
	detailEmpty = lipgloss.NewStyle().Foreground(muted).Italic(true)
)

// ---------------------------------------------------------------------------
// Model
// ---------------------------------------------------------------------------

type mode int

const (
	modeBrowse mode = iota
	modeEdit
)

type model struct {
	all     []entry
	visible []entry // entries currently shown, parallel to table rows

	search textinput.Model
	edit   textinput.Model
	table  table.Model
	mode   mode

	showDisabled  bool
	width, height int

	cfgPath   string
	status    string
	statusErr bool

	run   string // command to execute after the TUI exits (ctrl+e flow)
	paste string // command to hand back to the shell's prompt (enter)
}

func newModel(all []entry, cfgPath, status string, statusErr bool) model {
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.PromptStyle = lipgloss.NewStyle().Foreground(accent)
	ti.Placeholder = "search aliases, commands, descriptions…"
	ti.CharLimit = 80
	ti.Focus()

	ed := textinput.New()
	ed.Prompt = "$ "
	ed.PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("86"))
	ed.CharLimit = 0

	ts := table.DefaultStyles()
	ts.Header = ts.Header.
		BorderStyle(lipgloss.NormalBorder()).
		BorderForeground(muted).
		BorderBottom(true).
		Bold(true).
		Foreground(accent)
	ts.Selected = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("230")).
		Background(lipgloss.Color("57"))

	t := table.New(
		table.WithColumns([]table.Column{
			{Title: "ALIAS", Width: 14},
			{Title: "COMMAND", Width: 40},
			{Title: "DESCRIPTION", Width: 40},
		}),
		table.WithFocused(true),
		table.WithStyles(ts),
	)

	m := model{
		all: all, search: ti, edit: ed, table: t,
		width: 100, height: 30,
		cfgPath: cfgPath, status: firstLine(status), statusErr: statusErr,
	}
	m.resize()
	m.applyFilter()
	return m
}

// score ranks how well an entry matches the search terms (lower is better).
func score(e entry, terms []string) int {
	if len(terms) == 0 {
		return 0
	}
	name := strings.ToLower(e.Name)
	best := 3
	for _, t := range terms {
		switch {
		case name == t:
			best = min(best, 0)
		case strings.HasPrefix(name, t):
			best = min(best, 1)
		case strings.Contains(name, t):
			best = min(best, 2)
		}
	}
	return best
}

func (m *model) applyFilter() {
	terms := strings.Fields(strings.ToLower(m.search.Value()))

	var matched []entry
	for _, e := range m.all {
		if e.Disabled && !m.showDisabled {
			continue
		}
		hay := strings.ToLower(e.Name + " " + e.Command + " " + e.Description + " " + e.Category + " " + e.Shell + " " + e.Kind)
		ok := true
		for _, t := range terms {
			if !strings.Contains(hay, t) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, e)
		}
	}

	if len(terms) > 0 {
		sort.SliceStable(matched, func(i, j int) bool {
			return score(matched[i], terms) < score(matched[j], terms)
		})
	}

	rows := make([]table.Row, 0, len(matched))
	for _, e := range matched {
		name := e.Name
		if e.Disabled {
			name += " (off)"
		}
		desc := e.Description
		if desc == "" {
			desc = "—"
		}
		rows = append(rows, table.Row{name, e.Command, desc})
	}

	m.visible = matched
	m.table.SetRows(rows)
	m.table.SetCursor(0)
}

func (m *model) resize() {
	// Header and cell styles each add 1 column of padding on both sides.
	const padding = 2
	const nameW = 14
	avail := m.width - 2 - 3*padding - nameW
	if avail < 20 {
		avail = 20
	}
	cmdW := avail * 45 / 100
	descW := avail - cmdW

	m.table.SetColumns([]table.Column{
		{Title: "ALIAS", Width: nameW},
		{Title: "COMMAND", Width: cmdW},
		{Title: "DESCRIPTION", Width: descW},
	})
	m.table.SetWidth(m.width - 2)

	// title(1) + input(1) + detail box(5) + help(1) + margin(1)
	h := m.height - 9
	if h < 5 {
		h = 5
	}
	m.table.SetHeight(h)

	m.search.Width = m.width - 6
	m.edit.Width = m.width - 6
}

func (m model) selected() (entry, bool) {
	i := m.table.Cursor()
	if i < 0 || i >= len(m.visible) {
		return entry{}, false
	}
	return m.visible[i], true
}

func (m model) Init() tea.Cmd { return textinput.Blink }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resize()
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}

		// --- edit-before-run mode ---
		if m.mode == modeEdit {
			switch msg.String() {
			case "esc":
				m.mode = modeBrowse
				m.edit.Blur()
				return m, m.search.Focus()
			case "enter":
				if cmd := strings.TrimSpace(m.edit.Value()); cmd != "" {
					m.run = cmd
					return m, tea.Quit
				}
				return m, nil
			}
			var cmd tea.Cmd
			m.edit, cmd = m.edit.Update(msg)
			return m, cmd
		}

		// --- browse mode ---
		page := m.table.Height() - 2
		if page < 1 {
			page = 1
		}
		switch msg.String() {
		case "esc":
			if m.search.Value() != "" {
				m.search.SetValue("")
				m.applyFilter()
				return m, nil
			}
			return m, tea.Quit
		case "enter":
			if e, ok := m.selected(); ok {
				m.paste = e.Command
				return m, tea.Quit
			}
			return m, nil
		case "ctrl+e":
			if e, ok := m.selected(); ok {
				m.mode = modeEdit
				m.search.Blur()
				m.edit.SetValue(e.Command + " ")
				m.edit.CursorEnd()
				return m, m.edit.Focus()
			}
			return m, nil
		case "tab":
			m.showDisabled = !m.showDisabled
			m.applyFilter()
			return m, nil
		case "up", "ctrl+p":
			m.table.MoveUp(1)
			return m, nil
		case "down", "ctrl+n":
			m.table.MoveDown(1)
			return m, nil
		case "pgup":
			m.table.MoveUp(page)
			return m, nil
		case "pgdown":
			m.table.MoveDown(page)
			return m, nil
		case "ctrl+home":
			m.table.GotoTop()
			return m, nil
		case "ctrl+end":
			m.table.GotoBottom()
			return m, nil
		}
	}

	// Everything else (typing, cursor blink, …) goes to the active text input.
	var cmd tea.Cmd
	if m.mode == modeEdit {
		m.edit, cmd = m.edit.Update(msg)
		return m, cmd
	}
	before := m.search.Value()
	m.search, cmd = m.search.Update(msg)
	if m.search.Value() != before {
		m.applyFilter()
	}
	return m, cmd
}

func (m model) detailView() string {
	inner := m.width - 6 // border (2) + padding (2) + slack
	if inner < 10 {
		inner = 10
	}
	box := detailBox.Width(m.width - 2).Height(3)

	e, ok := m.selected()
	if !ok {
		return box.Render(detailDesc.Render("No matching aliases."))
	}

	head := detailName.Render(e.Name)
	shell := e.Shell
	if shell == "" {
		shell = "all shells"
	}
	if e.Kind != "" {
		shell = e.Kind + " alias"
	}
	where := shell
	if e.Source != "" {
		where += " · " + e.Source
	}
	head += countStyle.Render("  " + where)
	if e.Disabled {
		head += countStyle.Render("  (commented out)")
	}
	head = lipgloss.NewStyle().MaxWidth(inner).Render(head)
	cmd := detailCmd.Width(inner).Render("→ " + e.Command)

	var desc string
	if e.Description == "" {
		desc = detailEmpty.Width(inner).Render("no description — add one in " + m.cfgPath)
	} else {
		desc = detailDesc.Width(inner).Render(e.Description)
	}
	return box.Render(head + "\n" + cmd + "\n" + desc)
}

func (m model) View() string {
	total := 0
	for _, e := range m.all {
		if !e.Disabled || m.showDisabled {
			total++
		}
	}

	title := titleStyle.Render("nix-alias-browser") + "  " +
		countStyle.Render(fmt.Sprintf("%d/%d", len(m.visible), total))
	if m.status != "" {
		st := statusStyle
		if m.statusErr {
			st = errStyle
		}
		title += "  " + st.Render(m.status)
	}
	title = lipgloss.NewStyle().MaxWidth(m.width).Render(title)

	input := m.search.View()
	toggle := "show disabled"
	if m.showDisabled {
		toggle = "hide disabled"
	}
	help := fmt.Sprintf("enter paste • ctrl+e edit & run • ↑/↓ pgup/pgdn • tab %s • esc clear/quit", toggle)

	if m.mode == modeEdit {
		input = m.edit.View()
		help = "editing command — enter run • esc cancel • ctrl+c quit"
	}
	help = helpStyle.MaxWidth(m.width).Render(help)

	return strings.Join([]string{
		title,
		input,
		m.table.View(),
		m.detailView(),
		help,
	}, "\n")
}

// ---------------------------------------------------------------------------
// main
// ---------------------------------------------------------------------------

// pasteCommand hands cmdline back to the calling shell. With -out it's written
// to that file (the zsh wrapper then pushes it onto the prompt with print -z);
// otherwise it's printed on stdout so it can be captured or copied.
func pasteCommand(cmdline, outPath string) {
	if outPath == "" {
		fmt.Println(cmdline)
		return
	}
	if err := os.WriteFile(outPath, []byte(cmdline), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "nix-alias-browser: couldn't write", outPath+":", err)
		fmt.Println(cmdline)
		os.Exit(1)
	}
}

// runCommand replaces the nix-alias-browser process with `$SHELL -c <cmdline>` so the
// command gets the terminal, signals, and exit code exactly as if typed.
func runCommand(cmdline string) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		shell = "/bin/sh"
		path = shell
	}
	fmt.Fprintf(os.Stderr, "$ %s\n", cmdline)
	err = syscall.Exec(path, []string{filepath.Base(shell), "-c", cmdline}, os.Environ())
	fmt.Fprintln(os.Stderr, "nix-alias-browser: exec failed:", err)
	os.Exit(1)
}

// listFlag collects a flag given more than once.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, expandHome(v)); return nil }

// printSources shows which files would be read, for checking discovery.
func printSources(files []string, native []entry, where string) {
	if len(files) == 0 && len(native) == 0 {
		fmt.Printf("no Nix files with shellAliases/shellAbbrs found in %s\n", where)
		return
	}
	entries, _, _ := collectAliases(files, native)
	count := map[string]int{}
	var order []string
	for _, e := range entries {
		if count[e.Source] == 0 {
			order = append(order, e.Source)
		}
		count[e.Source]++
	}
	for _, f := range files {
		if count[f] == 0 {
			order = append(order, f)
		}
	}
	for _, f := range order {
		fmt.Printf("%4d  %s\n", count[f], f)
	}
}

func main() {
	var nixFiles listFlag
	flag.Var(&nixFiles, "nix", "read this Nix file instead of searching (repeatable)")
	dirs := flag.String("dirs", "/etc/nixos,~", "comma-separated directories to search for Nix files")
	depth := flag.Int("depth", 5, "how many directories deep to search")
	cfgPath := flag.String("config", defaultConfigPath(), "nix-alias-browser's alias/description file")
	outPath := flag.String("out", "", "write the command picked with enter to this file instead of stdout")
	useNative := flag.Bool("native", true, "also read aliases from git's and gh's own config (git config [alias], gh config.yml)")
	listSources := flag.Bool("sources", false, "list the Nix files nix-alias-browser reads and how many aliases each has, then exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("nix-alias-browser", version)
		return
	}

	files, where := []string(nixFiles), strings.Join(nixFiles, ", ")
	if len(files) == 0 {
		var roots []string
		for _, d := range strings.Split(*dirs, ",") {
			if d = strings.TrimSpace(d); d != "" {
				roots = append(roots, d)
			}
		}
		files, where = discoverNixFiles(roots, *depth), strings.Join(roots, ", ")
	}

	var native []entry
	if *useNative {
		native = nativeAliases()
	}

	if *listSources {
		printSources(files, native, where)
		return
	}

	all, status, isErr := load(files, native, where, *cfgPath)

	final, err := tea.NewProgram(newModel(all, *cfgPath, status, isErr), tea.WithAltScreen()).Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "nix-alias-browser:", err)
		os.Exit(1)
	}
	fm, ok := final.(model)
	if !ok {
		return
	}
	switch {
	case fm.paste != "":
		pasteCommand(fm.paste, *outPath)
	case fm.run != "":
		runCommand(fm.run)
	}
}
