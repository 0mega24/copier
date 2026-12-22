package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func cliFixture(t *testing.T) {
	t.Helper()
	_, url := startRelay(t, testToken)
	newMachine(t)
	for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY", "COPIER_URL", "COPIER_BOARD"} {
		t.Setenv(name, "")
	}
	t.Setenv("COPIER_URL", url)
	t.Setenv("COPIER_TOKEN", testToken)
	t.Setenv("COPIER_BOARD", "agents")
	t.Setenv("COPIER_DEVICE", "vm-1")
	mustCopier(t, "", "join", url)
}

// One agent copies a picture and its machine goes away. Another agent waits for it and reads it.
func TestAgentHandsProofToAnotherMachine(t *testing.T) {
	cliFixture(t)
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("pixels", 500_000)
	mustCopier(t, "earlier", "copy")
	got := make(chan string)
	go func() {
		out, _ := copier(t, "", "paste", "--after", "1")
		got <- out
	}()
	mustCopier(t, png, "copy", "--note", "login page renders")
	if out := <-got; out != png {
		t.Fatalf("got %d bytes, want %d", len(out), len(png))
	}
	newMachine(t)
	if out := mustCopier(t, "", "paste"); out != png {
		t.Fatalf("the other machine got %d bytes, want %d", len(out), len(png))
	}
	var list []Description
	if err := json.Unmarshal([]byte(mustCopier(t, "", "history", "--json")), &list); err != nil {
		t.Fatal(err)
	}
	if last := list[len(list)-1]; last.Note != "login page renders" || last.Type != "image/png" || last.Origin != "vm-1" || last.Size != int64(len(png)) {
		t.Errorf("history = %+v", last)
	}
	if out := mustCopier(t, "", "history"); !strings.Contains(out, "2.9 MiB") || !strings.Contains(out, "login page renders") {
		t.Errorf("history:\n%s", out)
	}
	if out := mustCopier(t, "", "paste", "--revision", "1"); out != "earlier" {
		t.Errorf("revision 1 = %q", out)
	}
	if _, err := copier(t, "", "copy"); err == nil {
		t.Error("an empty copy must fail, not replace the last one")
	}
}

func TestFilesOnTheCommandLine(t *testing.T) {
	cliFixture(t)
	mustCopier(t, "", append([]string{"copy"}, testFiles(t)...)...)
	newMachine(t)
	destination := filepath.Join(t.TempDir(), "received")
	paths := strings.Split(strings.TrimSpace(mustCopier(t, "", "paste", "--files", destination)), "\n")
	if len(paths) != 2 {
		t.Fatalf("paste printed %q", paths)
	}
	checkTestFiles(t, paths[0], paths[1])
	if _, err := copier(t, "", "paste"); err == nil {
		t.Error("files must not go to standard output")
	}
}

func TestStandIns(t *testing.T) {
	cliFixture(t)
	for _, test := range []struct {
		stdin, copy, paste, want string
	}{
		{"", "wl-copy some words", "wl-paste", "some words\n"},
		{"", "wl-copy -- --flag", "wl-paste --no-newline", "--flag"},
		{"\x01\x02", "wl-copy --type application/x-test", "wl-paste -t application/x-test", "\x01\x02"},
		{"\x01\x02", "wl-copy --type application/x-test", "wl-paste -l", "application/x-test\n"},
		{"line\n", "xclip -selection clipboard", "xclip -selection clipboard -o", "line\n"},
	} {
		mustCopier(t, test.stdin, strings.Fields(test.copy)...)
		if got := mustCopier(t, "", strings.Fields(test.paste)...); got != test.want {
			t.Errorf("%s, then %s = %q, want %q", test.copy, test.paste, got, test.want)
		}
	}
	if _, err := copier(t, "", "wl-paste", "--watch", "cat"); err == nil {
		t.Error("an unknown option must fail")
	}
}
