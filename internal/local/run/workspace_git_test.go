package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/lightsagehq/lightsage-cli/internal/local/checks"
)

func TestWorkspaceGitCommands(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	dir := t.TempDir()
	sh := func(command string) (string, error) {
		cmd := exec.Command("sh", "-c", command)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TRACE=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("keep.txt", "before\n")
	if out, err := sh(baseline); err != nil {
		t.Fatal(out)
	}
	write("keep.txt", "after\n")
	names := []string{"with space.txt", "naïve.txt"}
	if runtime.GOOS != "windows" {
		names = append(names, "tab\tname.txt", "line\nbreak.txt")
	}
	for _, name := range names {
		write(name, "new\n")
	}

	diff, err := sh(diffCommand)
	if err != nil || !strings.HasPrefix(diff, "diff --git") || !strings.Contains(diff, "+after") || strings.Contains(diff, "trace:") {
		t.Fatalf("diff (%v) = %q", err, diff)
	}
	list, err := sh(filesCommand)
	if files := splitFiles(list); err != nil || !slices.Equal(files, slices.Sorted(slices.Values(append(names, "keep.txt")))) {
		t.Fatalf("files (%v) = %q", err, files)
	}

	cut, err := sh(workspaceDiffCommand(100))
	note := "\n" + diffCutNote(100) + "\n" + checks.CutDiffFiles + "\n"
	if err != nil || !strings.HasPrefix(diff, cut[:100]) || !strings.HasPrefix(cut[100:], note) {
		t.Fatalf("cut diff (%v) = %q", err, cut)
	}
	for _, name := range []string{"keep.txt", "with space.txt"} {
		if !slices.Contains(strings.Split(cut[100+len(note):], "\n"), name) {
			t.Fatalf("cut diff doesn't list %s: %q", name, cut)
		}
	}
	if whole, _ := sh(workspaceDiffCommand(len(diff))); whole != diff {
		t.Fatalf("diff at the limit = %q", whole)
	}

	write(".git/index.lock", "")
	if locked, err := sh(diffCommand); err != nil || locked != diff {
		t.Fatalf("diff with a stale index.lock (%v) = %q", err, locked)
	}
	write(".git/index", "not an index")
	if rebuilt, err := sh(diffCommand); err != nil || rebuilt != diff {
		t.Fatalf("diff with a corrupt index (%v) = %q", err, rebuilt)
	}

	if out, err := sh("mkdir app && cd app && git init -q"); err != nil {
		t.Fatal(out)
	}
	nested, err := sh(diffCommand)
	if err != nil || !strings.HasPrefix(nested, diff) || !strings.Contains(nested, unreadNote) || !strings.Contains(nested, "'app/' does not have a commit") {
		t.Fatalf("diff with an empty nested repo (%v) = %q", err, nested)
	}
	if err := os.RemoveAll(filepath.Join(dir, "app")); err != nil {
		t.Fatal(err)
	}

	if os.Geteuid() != 0 {
		write("secret.txt", "s\n")
		if err := os.Chmod(filepath.Join(dir, "secret.txt"), 0); err != nil {
			t.Fatal(err)
		}
		partial, err := sh(diffCommand)
		if err != nil || !strings.HasPrefix(partial, diff) || !strings.Contains(partial, unreadNote) || !strings.Contains(partial, "secret.txt") {
			t.Fatalf("diff with an unreadable file (%v) = %q", err, partial)
		}
	}

	write(diffIndex+".lock", "")
	if out, err := sh(diffCommand); err == nil {
		t.Fatalf("diff after a fatal git add = %q", out)
	}
	if err := os.Remove(filepath.Join(dir, diffIndex+".lock")); err != nil {
		t.Fatal(err)
	}

	if out, err := sh("git tag -d " + baseTag + " && " + diffCommand); err == nil {
		t.Fatalf("diff without a baseline = %q", out)
	}
}

func TestWorkspaceDiffWithOnlyUnreadableChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	run := func(command string) (string, error) {
		cmd := exec.Command("sh", "-c", command)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(baseline); err != nil {
		t.Fatal(out)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("s\n"), 0); err != nil {
		t.Fatal(err)
	}
	if out, err := run(diffCommand); err == nil {
		t.Fatalf("an empty diff that may be missing a file = %q", out)
	}
	if err := os.Remove(filepath.Join(dir, "secret.txt")); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "secret")
	if err := os.Mkdir(secret, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(secret, 0o755) })
	if out, err := run(diffCommand); err == nil {
		t.Fatalf("an empty diff that may be missing a folder = %q", out)
	}
}
