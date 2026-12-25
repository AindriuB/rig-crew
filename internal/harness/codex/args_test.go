package codex

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig-crew/internal/harness"
	"github.com/AindriuB/rig-crew/internal/plan"
)

const testCwd = "/work/cwd"

func join(parts ...[]string) []string { return slices.Concat(parts...) }

// beforeAndAfterExec places an option on each side of the subcommand.
func beforeAndAfterExec(opt []string) [][]string {
	return [][]string{join(opt, []string{"exec", "hi"}), join([]string{"exec"}, opt, []string{"hi"})}
}

func mustRead(t *testing.T, args []string) (string, string, []string) {
	t.Helper()
	dir, profile, rest, _, err := readArgs(args, testCwd)
	if err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	return dir, profile, rest
}

func wantRefused(t *testing.T, args []string, say string) {
	t.Helper()
	_, _, _, _, err := readArgs(args, testCwd)
	if err == nil || !strings.Contains(err.Error(), say) {
		t.Errorf("%q: error %v, want one saying %q", args, err, say)
	}
}

func folderSpellings(dir string) [][]string {
	return [][]string{{"-C", dir}, {"-C" + dir}, {"-C=" + dir}, {"--cd", dir}, {"--cd=" + dir}}
}

func TestCodexArgs_Folder(t *testing.T) {
	for _, opt := range folderSpellings("/w/x") {
		for _, args := range beforeAndAfterExec(opt) {
			dir, _, rest := mustRead(t, args)
			if dir != "/w/x" || !reflect.DeepEqual(rest, []string{"exec", "hi"}) {
				t.Errorf("%q: folder %q, rest %q", args, dir, rest)
			}
		}
	}
	// No folder: cwd, and nothing removed. "-" is a value, not an option.
	args := []string{"-m", "o3", "--cdx", "exec", "hi"}
	if dir, _, rest := mustRead(t, args); dir != testCwd || !reflect.DeepEqual(rest, args) {
		t.Errorf("folder %q, rest %q", dir, rest)
	}
	if dir, _, _ := mustRead(t, []string{"-C", "-"}); dir != "-" {
		t.Errorf("folder %q, want -", dir)
	}
	for _, bad := range [][]string{
		{"-C"}, {"--cd"}, {"-C="}, {"--cd="}, {"-C", ""}, {"--cd", ""},
		{"-C", "--", "/w"}, {"--cd", "--search"}, {"-C", "-c", "model=x"},
	} {
		wantRefused(t, bad, "needs a folder")
		wantRefused(t, join([]string{"exec"}, bad), "needs a folder")
	}
}

// The session puts -C back where the user's folder option stood, so that no two
// arguments on either side of it are joined.
func TestCodexArgs_FolderKeepsItsPlace(t *testing.T) {
	for _, args := range [][]string{
		{"-i", "a.png", "-C", "/w", "fix it"},
		{"-i", "a.png", "-C", "/w", "exec", "hi"},
		{"-m", "-C", "/w", "fix it"},
		// Codex refuses the -c itself once -C is back after it.
		{"-c", "-C", "/w", "skills.config=[]"},
		{"exec", "-C", "/w", "hi"},
	} {
		dir, _, rest, at, err := readArgs(args, testCwd)
		if err != nil {
			t.Errorf("%q: %v", args, err)
			continue
		}
		if got := slices.Insert(slices.Clone(rest), at, "-C", dir); !reflect.DeepEqual(got, args) {
			t.Errorf("%q: put back at %d gives %q", args, at, got)
		}
	}
	args := []string{"exec", "hi"}
	if _, _, rest, at, err := readArgs(args, testCwd); err != nil || at != 0 || !reflect.DeepEqual(rest, args) {
		t.Errorf("no folder: place %d, rest %q, %v", at, rest, err)
	}
}

func TestCodexArgs_FolderWithSpaces(t *testing.T) {
	const want = " /w/my repo "
	for _, opt := range folderSpellings(want) {
		for _, args := range beforeAndAfterExec(opt) {
			if dir, _, _ := mustRead(t, args); dir != want {
				t.Errorf("%q: folder %q", args, dir)
			}
		}
	}
}

func TestCodexArgs_FolderTwiceRefused(t *testing.T) {
	for _, a := range folderSpellings("/a") {
		for _, b := range folderSpellings("/b") {
			wantRefused(t, join(a, b), "given twice")
			wantRefused(t, join(a, []string{"exec"}, b), "given twice")
		}
	}
}

func TestCodexArgs_Profile(t *testing.T) {
	for _, opt := range [][]string{{"-p", "n"}, {"-pn"}, {"-p=n"}, {"--profile", "n"}, {"--profile=n"}} {
		for _, args := range beforeAndAfterExec(opt) {
			_, profile, rest := mustRead(t, args)
			if profile != "n" || !reflect.DeepEqual(rest, args) {
				t.Errorf("%q: profile %q, rest %q", args, profile, rest)
			}
		}
		args := join([]string{"--"}, opt)
		if _, profile, _ := mustRead(t, args); profile != "" {
			t.Errorf("%q: profile %q", args, profile)
		}
	}
	for _, args := range [][]string{{"-p"}, {"--profile"}, {"-p", "--", "n"}, {"--profile", "--search"}, {"--profile-x"}} {
		if _, profile, _ := mustRead(t, args); profile != "" {
			t.Errorf("%q: profile %q, want none", args, profile)
		}
	}
}

func TestCodexArgs_ResumeAndForkRefused(t *testing.T) {
	const why = "cannot continue an earlier conversation, because it could belong to another role or worktree. " +
		"rig holds the state of the work, so start a new session and it picks the work up from there"
	for _, word := range []string{"resume", "fork"} {
		for _, args := range [][]string{
			{word}, {word, "--last"}, {"exec", word}, {"-m", word}, {"-C", word}, {"--cd", word},
			{"-p", word}, {"-c", word},
		} {
			wantRefused(t, args, why)
		}
		for _, args := range [][]string{{"--", word}, {"exec", "--", word}, {word + " the plan"}} {
			mustRead(t, args)
		}
	}
}

func TestCodexArgs_QueueAndAgentsRefused(t *testing.T) {
	const why = "cannot continue an earlier conversation, because it could belong to another role or worktree. " +
		"rig holds the state of the work, so start a new session and it picks the work up from there"
	for _, word := range []string{"queue", "agents"} {
		for _, args := range [][]string{
			{word}, {word, "--last"}, {word, "id", "do it"}, {"exec", word}, {"-m", "o3", word}, {"-C", "/w", word},
			{"-m", word}, {"-C", word}, {"--cd", word}, {"-p", word}, {"-c", word},
		} {
			wantRefused(t, args, "codex: "+word+" is refused: a session "+why)
		}
		for _, args := range [][]string{{"--", word}, {"exec", "--", word}, {word + " the plan"}} {
			mustRead(t, args)
		}
	}
	for _, args := range configSpellings("agents.x=1") {
		mustRead(t, args)
	}
}

func TestCodexArgs_WorktreeRefused(t *testing.T) {
	for _, opt := range [][]string{{"--worktree"}, {"--worktree=x"}} {
		for _, args := range beforeAndAfterExec(opt) {
			wantRefused(t, args, "--worktree")
		}
		mustRead(t, join([]string{"--"}, opt))
	}
}

func configSpellings(v string) [][]string {
	return [][]string{{"-c", v}, {"-c" + v}, {"-c=" + v}, {"--config", v}, {"--config=" + v}}
}

func TestCodexArgs_SessionOverridesRefused(t *testing.T) {
	for _, tc := range []struct{ value, key string }{
		{"developer_instructions=x", "developer_instructions"},
		{"developer_instructions.a=x", "developer_instructions"},
		{"shell_environment_policy={}", "shell_environment_policy"},
		{"shell_environment_policy.include_only=[]", "shell_environment_policy"},
		{"skills={config=[]}", "skills"},
		{"skills.config=[]", "skills"},
		{" skills =1", "skills"},
		{"\tskills.config =1", "skills"},
		{"skills", "skills"},
	} {
		for _, opt := range configSpellings(tc.value) {
			for _, args := range beforeAndAfterExec(opt) {
				wantRefused(t, args, "-c "+tc.key+" is refused: the session sets "+tc.key)
			}
			mustRead(t, join([]string{"--"}, opt))
		}
	}
}

func TestCodexArgs_OtherOverridesPass(t *testing.T) {
	for _, value := range []string{
		"model=o3", "skills_x=1", "developer_instructions_x=1", "shell_environment_policyx.a=1",
		"profiles.a.skills=1", "model=skills", "a=skills.config=1", "agents.x=1",
	} {
		for _, opt := range configSpellings(value) {
			for _, args := range beforeAndAfterExec(opt) {
				if _, _, rest := mustRead(t, args); !reflect.DeepEqual(rest, args) {
					t.Errorf("%q: rest %q", args, rest)
				}
			}
		}
	}
	// A dangling -c is Codex's to report, and the prompt is not its value.
	mustRead(t, []string{"-c"})
	mustRead(t, []string{"--config", "--", "skills=1"})
}

func TestCodexArgs_NothingReadAfterTheBareDashes(t *testing.T) {
	args := []string{"--", "-C", "/w", "-C", "/x", "resume", "fork", "--worktree", "-c", "skills=1", "-pn", "--"}
	dir, profile, rest := mustRead(t, args)
	if dir != testCwd || profile != "" || !reflect.DeepEqual(rest, args) {
		t.Errorf("folder %q, profile %q, rest %q", dir, profile, rest)
	}
	_, _, rest = mustRead(t, []string{"-C", "/w", "--", "-C", "/x"})
	if !reflect.DeepEqual(rest, []string{"--", "-C", "/x"}) {
		t.Errorf("rest %q", rest)
	}
}

func TestCodexArgs_ErrorsHoldNoValue(t *testing.T) {
	const secret = "s3cr3t"
	var cases [][]string
	for _, v := range []string{"developer_instructions=" + secret, "skills." + secret, "shell_environment_policy.set.K=" + secret} {
		cases = append(cases, configSpellings(v)...)
	}
	for _, args := range cases {
		_, _, _, _, err := readArgs(args, testCwd)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("%q: error %v", args, err)
		}
	}
}

func TestCodexSessionDir_UsesTheArguments(t *testing.T) {
	h := New()
	for _, tc := range []struct {
		args []string
		want string
	}{{[]string{"--cd", "/w/my repo"}, "/w/my repo"}, {[]string{"exec"}, testCwd}} {
		if dir, err := h.SessionDir(tc.args, testCwd); err != nil || dir != tc.want {
			t.Errorf("%q: %q, %v", tc.args, dir, err)
		}
	}
	for _, args := range [][]string{
		{"-C"}, {"-C", "a", "-C", "b"}, {"resume"}, {"fork"}, {"--worktree"}, {"-c", "skills=1"},
	} {
		if dir, err := h.SessionDir(args, testCwd); err == nil {
			t.Errorf("%q: %q, want an error", args, dir)
		}
	}
	// SessionArgs leaves the arguments alone until the session is built.
	args := []string{"-C", "/w", "exec"}
	got, err := h.SessionArgs(plan.Plan{}, harness.ActivationRequest{Args: args})
	if err != nil || !reflect.DeepEqual(got, args) {
		t.Errorf("SessionArgs %q, %v", got, err)
	}
}
