package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The page Andrew runs by hand with a real Codex. These tests run its blocks
// with stubs for codex and rig. Nothing here may start the real codex.

const (
	handcheckCodexPage   = "testdata/handcheck-codex/README.md"
	handcheckCodexFolder = "/private/tmp/rig-crew-codex-check"
	// The one line of the page that names the real codex. It never runs here.
	handcheckCodexAppLine = `export PATH="/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin:$PATH"`
	handcheckCodexPoints  = 11
)

type handcheckCodexBlock struct {
	section string // the point's number, or the first word of its heading
	info    string // what follows the opening fence
	prose   string // the text between the heading or block before and this one
	text    string
}

func handcheckCodexRead(t *testing.T) string {
	t.Helper()
	return strings.ReplaceAll(readFile(t, filepath.FromSlash(handcheckCodexPage)), "\r\n", "\n")
}

func handcheckCodexBlocks(page string) []handcheckCodexBlock {
	var out []handcheckCodexBlock
	var b handcheckCodexBlock
	in, section := false, ""
	for _, line := range strings.Split(page, "\n") {
		switch {
		case !in && strings.HasPrefix(strings.TrimSpace(line), "```"):
			in, b.section, b.info = true, section, strings.TrimPrefix(strings.TrimSpace(line), "```")
		case in && strings.TrimSpace(line) == "```":
			in = false
			out = append(out, b)
			b = handcheckCodexBlock{}
		case in:
			b.text += line + "\n"
		case strings.HasPrefix(line, "## "):
			words := strings.Fields(strings.TrimPrefix(line, "## "))
			section, b.prose = words[0], ""
			if words[0] == "Point" && len(words) > 1 {
				section = strings.TrimSuffix(words[1], ".")
			}
		default:
			b.prose += line + "\n"
		}
	}
	if in { // an unclosed fence is checked too
		out = append(out, b)
	}
	return out
}

var (
	handcheckCodexQuoted   = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	handcheckCodexComment  = regexp.MustCompile(`(^|\s)#`)
	handcheckCodexReserved = regexp.MustCompile(`(^|[\s;&|(])(path|status)=|\b(for|read)\s+(-\w+\s+)*(path|status)\b`)
	handcheckCodexRm       = regexp.MustCompile(`(^|\s)rm(\s|$)`)
	handcheckCodexAnyRm    = regexp.MustCompile(`(^|[^\w.-])rm($|[^\w.-])`)
	handcheckCodexAbsolute = regexp.MustCompile(`(^|[\s"'=<>])(~|/[^\s"'/])[^\s"']*`)
	// What the page has no need of, in quoted text too: a shell in a shell,
	// eval, and a command behind a backslash.
	handcheckCodexHidden = regexp.MustCompile(`\b(ba|z|da|k)?sh\s+(-\S+\s+)*-[a-zA-Z]*c\b|\beval\b|(^|[\s;&|(])\\[A-Za-z]`)
	handcheckCodexHome   = regexp.MustCompile(`\$\{?HOME\b`)
	// A word of a command, or a run of the shell's operators.
	handcheckCodexWord = regexp.MustCompile(`(?:'[^']*'|"[^"]*"|\\.|[^\s'"\\;&|<>()])+|[;&|<>()]+`)
)

// handcheckCodexProblems says what in the page could harm or is not said. A
// block after the first may only run commands behind the guard.
func handcheckCodexProblems(page string) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	app := 0
	for i, b := range handcheckCodexBlocks(page) {
		if b.info != "sh" && b.info != "sh model" {
			add("block %d is marked %q, not sh or sh model", i+1, b.info)
		}
		lines := strings.Split(strings.TrimRight(b.text, "\n"), "\n")
		for _, line := range lines {
			bad := func(why string) { add("block %d, %s: %s", i+1, why, line) }
			if line == handcheckCodexAppLine && i == 0 {
				app++
				continue
			}
			bare := handcheckCodexQuoted.ReplaceAllString(line, "Q")
			if strings.HasPrefix(strings.TrimSpace(line), "#") || handcheckCodexComment.MatchString(bare) {
				bad("a comment")
			}
			if handcheckCodexReserved.MatchString(bare) {
				bad("a variable zsh keeps for itself")
			}
			if strings.Contains(line, "auth.json") {
				bad("the sign-in file")
			}
			for _, m := range handcheckCodexAbsolute.FindAllString(line, -1) {
				p := strings.TrimLeft(m, " \t\"'=<>")
				if p != "/dev/null" && p != handcheckCodexFolder && !strings.HasPrefix(p, handcheckCodexFolder+"/") {
					bad("a path outside the check folder")
				}
			}
			if strings.Contains(line, "../") || strings.Contains(line, "/..") {
				bad("a path that goes up")
			}
			if handcheckCodexHidden.MatchString(line) {
				bad("a command that the checks cannot read")
			}
			if handcheckCodexAnyRm.MatchString(line) && !handcheckCodexSafeRm(line) {
				bad("rm of something that is not a literal path in the check folder")
			}
			free, session := handcheckCodexStarts(line, b.prose)
			if !free && b.info != "sh model" {
				bad("a model step that is not marked sh model")
			}
			// bash 3.2 types the next line into an open session.
			if session && len(lines) > 1 {
				bad("a session in a block with other lines")
			}
			if i > 0 && !handcheckCodexGuarded(bare) {
				bad("a command that does not go through the guard")
			}
			if i > 0 && handcheckCodexHome.MatchString(line) {
				bad("the home folder after the first block")
			}
			if i > 0 && (strings.ContainsRune(line, '`') || strings.Contains(line, "$(")) {
				bad("a command inside a command")
			}
		}
	}
	if strings.Contains("\n"+page, "\n~~~") {
		add("a fence that is not ```")
	}
	if app != 1 {
		add("the first block needs the line that puts the app's codex on PATH, once")
	}
	for n := 1; n <= handcheckCodexPoints; n++ {
		_, after, ok := strings.Cut(page, fmt.Sprintf("\n## Point %d.", n))
		section, _, _ := strings.Cut(after, "\n## ")
		if !ok || !strings.Contains(section, fmt.Sprintf("\nResult for point %d: pass / fail", n)) {
			add("point %d has no result line", n)
		}
	}
	return out
}

// handcheckCodexSafeRm reports that the line's one rm names only literal paths
// in the check folder.
func handcheckCodexSafeRm(line string) bool {
	at := handcheckCodexRm.FindStringIndex(line)
	if at == nil {
		return false
	}
	named := 0
	for _, w := range strings.Fields(line[at[1]:]) {
		if strings.HasPrefix(w, "-") && named == 0 {
			continue
		}
		if len(w) > 1 && w[0] == '"' && w[len(w)-1] == '"' {
			w = w[1 : len(w)-1]
		}
		if w != handcheckCodexFolder && !strings.HasPrefix(w, handcheckCodexFolder+"/") || strings.ContainsAny(w, "$*?[{}`;&|\"'\\") || strings.Contains(w, "..") {
			return false
		}
		named++
	}
	return named > 0
}

// handcheckCodexStarts looks at every word codex that the line runs. free says
// that none can call the model, session that one takes over the terminal.
func handcheckCodexStarts(line, prose string) (free, session bool) {
	free = true
	words := handcheckCodexWord.FindAllString(line, -1)
	if len(words) > 1 && words[0] == "command" && words[1] == "-v" {
		return free, false
	}
	for i, w := range words {
		name := strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(w)
		if path.Base(name) != "codex" || i > 0 && words[i-1] == "--harness" {
			continue
		}
		args := words[i+1:]
		if end := slices.IndexFunc(args, func(a string) bool { return strings.ContainsAny(a[:1], ";&|<>()") }); end >= 0 {
			args = args[:end]
		}
		rest := args
		for len(rest) > 1 && (rest[0] == "--profile" || rest[0] == "--cd") {
			rest = rest[2:]
		}
		switch {
		case i > 0 && words[i-1] == "--" && slices.Contains(words[:i], "--dry-run"),
			slices.Equal(rest, []string{"debug", "prompt-input"}),
			slices.Equal(args, []string{"--version"}), slices.Equal(args, []string{"logout"}):
		case len(args) == 0 && strings.Contains(prose, "Send no message"):
			session = true // only a slash command is typed there
		default:
			free, session = false, true
		}
	}
	return free, session
}

// handcheckCodexGuarded reports that every command of the line, its quoted
// text taken out, runs only when the guard passes, or only reads.
func handcheckCodexGuarded(bare string) bool {
	bare = strings.TrimSuffix(bare, " >/dev/null")
	if strings.ContainsAny(bare, ";<>`") || strings.Contains(bare, "$(") {
		return false
	}
	if bare == "sh "+handcheckCodexFolder+"/list-real-home.sh | diff "+handcheckCodexFolder+"/real-before.txt - && echo Q || echo Q" {
		return true
	}
	if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(bare, "||", ""), "&&", ""), "&") {
		return false
	}
	parts := strings.Split(bare, " | ")
	if strings.HasPrefix(parts[0], "printf Q") && len(parts) > 1 {
		parts = parts[1:]
	}
	if !strings.HasPrefix(parts[0], "rcc_run ") || strings.Contains(bare, "&&") || strings.Contains(bare, "||") {
		return false
	}
	for _, p := range parts[1:] {
		if p != "rcc_skills" {
			return false
		}
	}
	return true
}

func TestHandcheckCodex_PageIsSafe(t *testing.T) {
	page := handcheckCodexRead(t)
	if got := handcheckCodexProblems(page); len(got) > 0 {
		t.Fatalf("the page:\n%s", strings.Join(got, "\n"))
	}
	const f = handcheckCodexFolder
	// in puts a line at the start of the second block.
	in := func(line string) func(string) string {
		return func(p string) string {
			second := handcheckCodexBlocks(p)[1].text
			return strings.Replace(p, second, line+"\n"+second, 1)
		}
	}
	swap := func(old, new string) func(string) string {
		return func(p string) string { return strings.Replace(p, old, new, 1) }
	}
	for name, change := range map[string]func(string) string{
		"a comment line":            in("# then this"),
		"a comment after a command": in("rcc_run " + f + " git log # then this"),
		"a variable path":           in("rcc_run " + f + " env path=x git log"),
		"a variable status":         swap("RCC_SRC=\n", "RCC_SRC=\nstatus=0\n"),
		"rm of the home":            in(`rcc_run ` + f + ` rm -rf "$HOME"`),
		"rm through a variable":     in("rcc_run " + f + ` rm -rf "$RCC_SRC"`),
		"rm outside":                in("rcc_run " + f + " rm -rf /private/tmp/other"),
		"rm that climbs out":        in("rcc_run " + f + " rm -rf " + f + "/../other"),
		"rm of a relative path":     in("rcc_run " + f + " rm -rf home"),
		"the sign-in file":          in("rcc_run " + f + " cat home/.codex/auth.json"),
		"a sign-in not marked":      swap("```sh model\n", "```sh\n"),
		"a prompt not marked":       in("rcc_run " + f + " codex 'say hello'"),
		"a session not marked":      in("rcc_run " + f + " codex"),
		"a command with no guard":   in("codex login"),
		"a prompt behind env":       in("rcc_run " + f + " env A=1 codex 'say hello'"),
		"a prompt behind sh -c":     in("rcc_run " + f + " sh -c 'codex exec hello'"),
		"a prompt that looks free":  in("rcc_run " + f + " codex exec 'debug prompt-input'"),
		"a prompt like a dry run":   in("rcc_run " + f + " codex exec 'a run --dry-run b'"),
		"rm behind sh -c":           in("rcc_run " + f + " sh -c 'rm -rf home'"),
		"rm behind a backslash":     in("rcc_run " + f + ` \rm -rf home`),
		"rm of HOME behind sh -c":   in("rcc_run " + f + ` sh -c 'rm -rf "${HOME}"'`),
		"a command in quotes":       in("rcc_run " + f + ` git log "$(codex login)"`),
		"a tilde fence":             swap("\n## Folders and packs\n", "\n## Folders and packs\n\n~~~sh\ncodex login\n~~~\n"),
		"a session with more lines": swap(" codex login\n", " codex login\nrcc_run "+f+" git log\n"),
		"a second command":          in("rcc_run " + f + " git log && codex login"),
		"a write by redirection":    in("rcc_run " + f + " git log > " + f + "/log"),
		"a path in the real home":   in("rcc_run " + f + " cp config.base ~/.codex/config.toml"),
		"another fence":             swap("```sh\n", "```bash\n"),
		"no result line":            swap("\nResult for point 7: pass / fail", "\nResult: pass / fail"),
		"no point":                  swap("\n## Point 11.", "\n## The last point."),
	} {
		changed := change(page)
		if changed == page {
			t.Fatalf("%s: the page was not changed", name)
		}
		if len(handcheckCodexProblems(changed)) == 0 {
			t.Errorf("%s: not found", name)
		}
	}
}

// handcheckCodexRun is a scratch place for one run of the page's blocks.
type handcheckCodexRun struct {
	root   string // real path of the scratch folder
	folder string // stands for the page's fixed folder
	decoy  string // stands for the real home
	stubs  string
	log    string // what the stubs were called with
	blocks []handcheckCodexBlock
}

// handcheckCodexStub logs its call, each word ended by a NUL.
const handcheckCodexStub = `#!/bin/sh
{ printf '%%s\0' CALL %[1]s "$HANDCHECK_BLOCK" "$#" "$PWD" "$HOME" "$CODEX_HOME" "$GIT_CONFIG_GLOBAL"
  for a in "$@"; do printf '%%s\0' "$a"; done; } >> '%[2]s'
`

func newHandcheckCodexRun(t *testing.T) *handcheckCodexRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the page is for a Unix shell")
	}
	page := handcheckCodexRead(t)
	// Nothing of an unsafe page is run.
	if got := handcheckCodexProblems(page); len(got) > 0 {
		t.Fatalf("not run, because the page:\n%s", strings.Join(got, "\n"))
	}
	root := realPath(t, t.TempDir())
	if strings.ContainsAny(root, " '\"$") {
		t.Fatalf("the scratch folder cannot be written into the page: %s", root)
	}
	r := &handcheckCodexRun{root: root, folder: root + "/check", decoy: root + "/real-home", stubs: root + "/stubs", log: root + "/calls"}
	for name, data := range map[string]string{
		".codex/config.toml": "model = \"decoy\"\n", ".codex/auth.json": "decoy\n",
		".agents/skills/mine/SKILL.md": "decoy\n", ".rig-crew/manifest.json": "{}\n", ".rig/workflows/mine.json": "{}\n",
		".claude/settings.json": "{}\n", ".claude/rules/mine.md": "decoy\n",
		".claude/skills/mine/SKILL.md": "decoy\n", ".claude/plugins/mine.json": "{}\n",
		".gitconfig": "[user]\n\tname = Decoy\n",
	} {
		writeFile(t, filepath.Join(r.decoy, filepath.FromSlash(name)), data)
	}
	if err := os.MkdirAll(r.root+"/tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	codexStub := fmt.Sprintf(handcheckCodexStub, "codex", r.log) +
		fmt.Sprintf("[ -z \"${CODEX_SQLITE_HOME+set}${CODEX_ROLLOUT_TRACE_ROOT+set}\" ] || echo \"$HANDCHECK_BLOCK $*\" >> '%s/moved-files'\n", r.root) +
		fmt.Sprintf("case \"$1:$CODEX_HOME\" in 'login:%s/'*) printf 'stub\\n' > \"$CODEX_HOME/auth.json\"; cp \"$CODEX_HOME/config.toml\" '%s/login-config' ;; esac\n", r.folder, r.root) +
		fmt.Sprintf("if [ \"$HANDCHECK_BLOCK\" = 8 ] && [ -f .codex/config.toml ]; then cp .codex/config.toml '%s/project-config'; fi\n", r.root)
	rigStub := fmt.Sprintf(handcheckCodexStub, "rig", r.log) +
		"case \"$1\" in\nversion) echo 1.4.0 ;;\nworkflow) echo '{\"valid\":true,\"problems\":[]}' ;;\nesac\n"
	for name, script := range map[string]string{"codex": codexStub, "rig": rigStub} {
		writeFile(t, r.stubs+"/"+name, script)
		if err := os.Chmod(r.stubs+"/"+name, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range handcheckCodexBlocks(page) {
		if strings.Contains(b.text, handcheckCodexAppLine) {
			b.text = strings.Replace(b.text, handcheckCodexAppLine, `export PATH='`+r.stubs+`':"$PATH"`, 1)
		}
		b.text = strings.ReplaceAll(b.text, handcheckCodexFolder, r.folder)
		if strings.Contains(b.text, "/Applications") || strings.Contains(b.text, handcheckCodexFolder) {
			t.Fatalf("not run, because a path was not replaced:\n%s", b.text)
		}
		r.blocks = append(r.blocks, b)
	}
	return r
}

// stubbed stops the shell unless codex and rig are the stubs.
func (r *handcheckCodexRun) stubbed() string {
	return fmt.Sprintf("[ \"$(command -v codex)\" = '%[1]s/codex' ] || exit 99\n[ \"$(command -v rig)\" = '%[1]s/rig' ] || exit 99\n", r.stubs)
}

// block is one block as the script holds it.
func (r *handcheckCodexRun) block(i int) string {
	return fmt.Sprintf("echo 'BLOCK %d'\nexport HANDCHECK_BLOCK=%s\n%s", i+1, r.blocks[i].section, r.blocks[i].text)
}

// shell runs body in one new shell that starts in the checkout with the decoy
// as its home, and gives what it printed.
func (r *handcheckCodexRun) shell(t *testing.T, body string) string {
	t.Helper()
	args := []string{"-f"}
	sh, err := exec.LookPath("zsh")
	if err != nil {
		args = []string{"--noprofile", "--norc"}
		if sh, err = exec.LookPath("bash"); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{
		"HOME=" + r.decoy, "XDG_CONFIG_HOME=" + r.root + "/xdg", "CODEX_HOME=" + r.decoy + "/.codex",
		"GIT_CONFIG_GLOBAL=" + r.decoy + "/.gitconfig", "ZDOTDIR=" + r.decoy, "TMPDIR=" + r.root + "/tmp", "GOTOOLCHAIN=local",
		"CODEX_SQLITE_HOME=" + r.decoy + "/.codex", "CODEX_ROLLOUT_TRACE_ROOT=" + r.decoy + "/.codex",
	}
	dirs := []string{r.stubs}
	for _, tool := range []string{"go", "git"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, filepath.Dir(p))
	}
	env = append(env, "PATH="+strings.Join(append(dirs, "/usr/bin", "/bin", "/usr/sbin", "/sbin"), ":"))
	// Keep Go's caches and settings, which the decoy home would otherwise move.
	for _, key := range []string{"GOENV", "GOCACHE", "GOPATH", "GOMODCACHE"} {
		out, err := exec.Command("go", "env", key).Output()
		if err != nil {
			t.Fatal(err)
		}
		env = append(env, key+"="+strings.TrimSpace(string(out)))
	}
	script := r.root + "/page.sh"
	writeFile(t, script, fmt.Sprintf("[ \"$HOME\" = '%s' ] || exit 98\n", r.decoy)+r.stubbed()+body)
	cmd := exec.Command(sh, append(args, script)...)
	cmd.Env = env
	cmd.Dir, err = filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", sh, err, out)
	}
	return string(out)
}

type handcheckCodexCall struct {
	tool, section, pwd, home, codexHome, gitConfig string
	args                                           []string
}

func (r *handcheckCodexRun) calls(t *testing.T) []handcheckCodexCall {
	t.Helper()
	data, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	words := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	var out []handcheckCodexCall
	for i := 0; i < len(words); {
		var n int
		if _, err := fmt.Sscan(words[i+3], &n); words[i] != "CALL" || err != nil {
			t.Fatalf("bad log at %d: %q", i, words[i:])
		}
		c := handcheckCodexCall{tool: words[i+1], section: words[i+2], pwd: words[i+4], home: words[i+5], codexHome: words[i+6], gitConfig: words[i+7]}
		c.args = words[i+8 : i+8+n]
		out = append(out, c)
		i += 8 + n
	}
	return out
}

// setting is the value of the -c argument for key, or "".
func (c handcheckCodexCall) setting(key string) string {
	for i := 1; i < len(c.args); i++ {
		if v, ok := strings.CutPrefix(c.args[i], key+"="); ok && c.args[i-1] == "-c" {
			return v
		}
	}
	return ""
}

var handcheckCodexOff = regexp.MustCompile(`\{path="([^"]*)",enabled=false\}`)

func TestHandcheckCodex_PageRuns(t *testing.T) {
	r := newHandcheckCodexRun(t)
	before := snapshot(t, r.decoy)

	body := "set -e\nset -o pipefail\n"
	for i := range r.blocks {
		block := r.block(i)
		// There run is meant to refuse, and a terminal has no pipefail.
		if strings.Contains(block, " mv moving moved\n") {
			block = "set +o pipefail\n" + block + "set -o pipefail\n"
		}
		body += block + r.stubbed()
		if i == 0 {
			body += fmt.Sprintf("cp '%s/real-before.txt' '%s/listed'\n", r.folder, r.root)
		}
	}
	out := r.shell(t, body)

	if strings.Contains(out, "STOP:") || !strings.Contains(out, "check passed") || !strings.Contains(out, "SAME:") {
		t.Errorf("the page did not go through:\n%s", out)
	}
	after := snapshot(t, r.decoy)
	// On macOS go build keeps its counters under the home it is given.
	for _, m := range []map[string]string{before, after} {
		maps.DeleteFunc(m, func(p, _ string) bool { return strings.HasPrefix(p, filepath.Join(r.decoy, "Library")) })
	}
	if !maps.Equal(before, after) {
		t.Errorf("the real home changed: %v", slices.Sorted(maps.Keys(after)))
	}
	// The page's own list holds the decoys, so SAME says something.
	listed := readFile(t, r.root+"/listed")
	for _, name := range []string{".codex/auth.json", ".agents/skills/mine/SKILL.md", ".rig-crew/manifest.json", ".rig/workflows/mine.json",
		".claude/settings.json", ".claude/rules/mine.md", ".claude/skills/mine/SKILL.md", ".claude/plugins/mine.json"} {
		if !strings.Contains(listed, r.decoy+"/"+name+" ") {
			t.Errorf("the page does not list %s:\n%s", name, listed)
		}
	}
	if _, err := os.Lstat(r.folder); !os.IsNotExist(err) {
		t.Errorf("the check folder is still there: %v", err)
	}

	for _, want := range [][2]string{{"config-skill-off", "codexcheck-skill"}, {"config-filters-rig-variables", "RIG_ACTOR"}} {
		if !regexp.MustCompile(`(?m)^.*` + want[0] + `.*` + want[1]).MatchString(out) {
			t.Errorf("no report %s naming %s:\n%s", want[0], want[1], out)
		}
	}
	if got := readFile(t, r.root+"/login-config"); !strings.Contains(got, "cli_auth_credentials_store = \"file\"\n") {
		t.Errorf("the sign-in is not kept in the check folder: %q", got)
	}
	project := regexp.MustCompile(`(?m)^\[shell_environment_policy\.set\]\nRIG_ACTOR = "([^"]*)"`).FindStringSubmatch(readFile(t, r.root+"/project-config"))
	if project == nil || project[1] == "tech-lead" {
		t.Errorf("the project config of point 8 does not set another actor: %q", project)
	}
	if !slices.ContainsFunc(r.calls(t), func(c handcheckCodexCall) bool { return c.tool == "codex" && slices.Equal(c.args, []string{"logout"}) }) {
		t.Error("the page does not sign out")
	}

	var sessions []handcheckCodexCall
	codexCalls := 0
	for _, c := range r.calls(t) {
		if c.tool != "codex" {
			continue
		}
		codexCalls++
		for _, p := range []string{c.home, c.codexHome, c.gitConfig} {
			if !strings.HasPrefix(p, r.folder+"/") {
				t.Errorf("point %s: codex %q saw %s outside the folder", c.section, c.args, p)
			}
		}
		if slices.Contains([]string{"3", "4", "8", "9"}, c.section) && c.setting("shell_environment_policy.set") != "" {
			sessions = append(sessions, c)
		}
	}
	if codexCalls == 0 {
		t.Fatalf("codex was never started:\n%s", out)
	}
	if moved, err := os.ReadFile(r.root + "/moved-files"); !os.IsNotExist(err) {
		t.Errorf("codex was started with a variable that moves its files: %v\n%s", err, moved)
	}

	const (
		linked  = "repo/.agents/skills/linked/codexcheck-linked/SKILL.md"
		skill   = "repo/.agents/skills/codexcheck-skill/SKILL.md"
		deeper  = "repo/.agents/skills/codexcheck-skill/deeper/SKILL.md"
		tlEntry = "repo/.agents/skills/rig-crew-tech-lead/SKILL.md"
		tlShape = "repo/.agents/skills/tech-shape/SKILL.md"
		tlADR   = "repo/.agents/skills/decision-record/SKILL.md"
		poEntry = "home/.agents/skills/rig-crew-product-owner/SKILL.md"
		poFind  = "home/.agents/skills/discover/SKILL.md"
		poAim   = "home/.agents/skills/measure/SKILL.md"
		poNeeds = "home/.agents/skills/requirements/SKILL.md"
	)
	type session struct {
		section, dir, actor string
		off                 []string
	}
	techLead := []string{skill, deeper, tlEntry, poEntry, poFind, poAim, poNeeds}
	productOwner := []string{skill, deeper, tlEntry, tlShape, tlADR, poEntry}
	withPack := []string{tlEntry, poEntry, poFind, poAim, poNeeds}
	spaced := []string{"tech lead/.agents/skills/rig-crew-tech-lead/SKILL.md", poEntry, poFind, poAim, poNeeds}
	want := []session{
		{"3", "repo", "tech-lead", append([]string{linked, "shared/.agents/skills/codexcheck-linked/SKILL.md"}, techLead...)},
		{"4", "repo", "product-owner", productOwner}, // debug prompt-input
		{"4", "repo", "tech-lead", techLead},
		{"4", "repo", "product-owner", productOwner}, // /skills
		{"4", "repo", "tech-lead", techLead},
		{"8", "repo", "tech-lead", withPack},
		{"9", "tech lead", "tech-lead", spaced}, // debug prompt-input
		{"9", "tech lead", "tech-lead", spaced},
	}
	if len(sessions) != len(want) {
		t.Fatalf("got %d sessions in points 3, 4, 8 and 9, want %d: %+v", len(sessions), len(want), sessions)
	}
	for i, w := range want {
		c := sessions[i]
		at := slices.Index(c.args, "-C")
		if c.section != w.section || at < 0 || c.args[at+1] != r.folder+"/"+w.dir {
			t.Errorf("session %d: point %s, args %q, want point %s in %s", i, c.section, c.args, w.section, w.dir)
		}
		set := fmt.Sprintf("{RIG_ACTOR=%q,RIG_WORKFLOW=%q}", w.actor, r.folder+"/home/.rig/workflows/team-handoff.json")
		if got := c.setting("shell_environment_policy.set"); got != set {
			t.Errorf("session %d, point %s: actor %s, want %s", i, w.section, got, set)
		}
		var off, wantOff []string
		for _, m := range handcheckCodexOff.FindAllStringSubmatch(c.setting("skills.config"), -1) {
			off = append(off, strings.TrimPrefix(m[1], r.folder+"/"))
		}
		wantOff = slices.Clone(w.off)
		slices.Sort(off)
		slices.Sort(wantOff)
		if !slices.Equal(off, wantOff) {
			t.Errorf("session %d, point %s: switched off\n%q\nwant\n%q", i, w.section, off, wantOff)
		}
	}
}

// A first block that stops leaves HOME as it was, so that the next try in the
// same terminal still lists the real home.
func TestHandcheckCodex_SecondTry(t *testing.T) {
	r := newHandcheckCodexRun(t)
	checkout, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	first := r.block(0) + r.stubbed()
	out := r.shell(t, strings.Join([]string{
		"mkdir '" + r.folder + "'", first, "echo \"HOME=$HOME\"", // left from before
		"rmdir '" + r.folder + "'", `cd "$TMPDIR"`, first, "echo \"HOME=$HOME\"", // no build here
		"rm -r '" + r.folder + "'", "cd '" + checkout + "'", first, "",
	}, "\n"))
	if got := strings.Count(out, "HOME="+r.decoy+"\n"); got != 2 {
		t.Errorf("HOME was changed by a try that stopped:\n%s", out)
	}
	if strings.Count(out, "check passed") != 1 || strings.Count(out, "STOP: do not go on") != 2 {
		t.Errorf("want two tries that stop and then one that passes:\n%s", out)
	}
	if got := readFile(t, r.folder+"/real-home"); got != r.decoy+"\n" {
		t.Errorf("the real home is taken to be %q", got)
	}
}

// handcheckCodexTree is the content of everything in a folder, by its path in it.
func handcheckCodexTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return out // gone, or never made: the caller sees the difference
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || !d.Type().IsRegular() {
			out[rel] = d.Type().String()
			return err
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHandcheckCodex_Guard(t *testing.T) {
	r := newHandcheckCodexRun(t)
	later := ""
	for i := 1; i < len(r.blocks); i++ {
		later += r.block(i)
	}
	// unchanged fails unless the folder is as the copy, and no stub was called.
	unchanged := func(t *testing.T, how, copied string) {
		t.Helper()
		was, is := handcheckCodexTree(t, copied), handcheckCodexTree(t, r.folder)
		if !maps.Equal(was, is) {
			t.Errorf("%s: the check folder changed: had %v, has %v", how, slices.Sorted(maps.Keys(was)), slices.Sorted(maps.Keys(is)))
		}
		if calls := r.calls(t); len(calls) > 0 {
			t.Errorf("%s: called %+v", how, calls)
		}
	}
	// One shell runs the first block, and each case breaks a copy of it.
	cases := map[string]string{
		"no mark that the folder was made": "unset RCC_MADE",
		"the real home":                    "export HOME='" + r.decoy + "'",
		"no HOME":                          "unset HOME",
		"no XDG_CONFIG_HOME":               "unset XDG_CONFIG_HOME",
		"no CODEX_HOME":                    "unset CODEX_HOME",
		"no GIT_CONFIG_GLOBAL":             "unset GIT_CONFIG_GLOBAL",
		"no GIT_CONFIG_NOSYSTEM":           "unset GIT_CONFIG_NOSYSTEM",
		"an actor":                         "export RIG_ACTOR=someone",
		"a Codex state folder":             "export CODEX_SQLITE_HOME='" + r.decoy + "'",
		"a Codex trace folder":             "export CODEX_ROLLOUT_TRACE_ROOT='" + r.decoy + "'",
		"a workflow":                       "export RIG_WORKFLOW=some",
	}
	names := slices.Sorted(maps.Keys(cases))
	body := fmt.Sprintf("%s\ncp -R '%s' '%s/first'\n", r.block(0), r.folder, r.root)
	for i, name := range names {
		body += fmt.Sprintf("(\n%s\n%s)\ncp -R '%s' '%s/after-%d'\n", cases[name], later, r.folder, r.root, i)
	}
	out := r.shell(t, body+"true\n")
	if !strings.Contains(out, "STOP:") {
		t.Fatalf("the guard never spoke:\n%s", out)
	}
	for i, name := range names {
		was, is := handcheckCodexTree(t, r.root+"/first"), handcheckCodexTree(t, fmt.Sprintf("%s/after-%d", r.root, i))
		if !maps.Equal(was, is) {
			t.Errorf("%s: the check folder changed: %v", name, slices.Sorted(maps.Keys(is)))
		}
	}
	unchanged(t, "after every case", r.root+"/first")

	// A new shell, as a new terminal is.
	decoy := snapshot(t, r.decoy)
	r.shell(t, later+"true\n")
	unchanged(t, "a shell without the first block", r.root+"/first")
	if !maps.Equal(decoy, snapshot(t, r.decoy)) {
		t.Error("a shell without the first block changed the real home")
	}
}
