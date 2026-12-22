package mcpserver

import (
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func streamOutput(max int, chunks ...string) output {
	b := endsBuffer{max: max}
	for _, c := range chunks {
		_, _ = b.Write([]byte(c))
	}
	return b.output()
}

func testLines(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "ok %06d - a test that passed\n", i)
	}
	return b.String()
}

const (
	gapText = "characters left out here"
	big     = defaultMaxRunBytes
)

func TestJoinOutputShortIsUntouched(t *testing.T) {
	for _, c := range []struct{ stdout, stderr, want string }{
		{"", "", ""},
		{"  out\n", "", "out"},
		{"", "err\n", "err"},
		{"out\n", "err\n", "out\nerr"},
		{"bad \xff byte", "", "bad \uFFFD byte"},
		{strings.Repeat("a", maxOutput), "", strings.Repeat("a", maxOutput)},
	} {
		if got := joinOutput(streamOutput(big, c.stdout), streamOutput(big, c.stderr)); got != c.want {
			t.Errorf("%.20q + %.20q = %.60q", c.stdout, c.stderr, got)
		}
	}
}

func TestJoinOutputKeepsStartAndEnd(t *testing.T) {
	const summary = "not ok 9999 - login fails\n# pass 99\n# fail 1"
	long := testLines(1, 4000)    // over maxOutput
	huge := testLines(1, 100_000) // over what is kept in memory too
	for _, c := range []struct{ name, stdout, stderr string }{
		{"long", long + summary, ""},
		{"huge", huge + summary, ""},
		{"on stderr", "", huge + summary},
		{"many warnings after it", long + summary, strings.Repeat("warning: old API\n", 100_000)},
		{"one endless line before it", strings.Repeat("x", 3_000_000) + "\n" + summary, ""},
	} {
		got := joinOutput(streamOutput(big, c.stdout), streamOutput(big, c.stderr))
		if !strings.Contains(got, summary) {
			t.Errorf("%s: the summary is gone", c.name)
		}
		if first := (c.stdout + c.stderr)[:20]; !strings.HasPrefix(got, first) {
			t.Errorf("%s: starts with %.40q", c.name, got)
		}
		if !strings.Contains(got, gapText) {
			t.Errorf("%s: doesn't say that something is left out", c.name)
		}
		if n := utf8.RuneCountInString(got); n > maxOutput+300 || n < maxOutput/2-100 {
			t.Errorf("%s: %d characters", c.name, n)
		}
	}
}

func TestOutputCutsAtLinesAndCounts(t *testing.T) {
	text := strings.TrimSpace(testLines(1, 5000))
	got := streamOutput(big, text).cut(10_000)
	head, rest, _ := strings.Cut(got, "\n... [mcp: output too long, about ")
	count, tail, ok := strings.Cut(rest, " characters left out here] ...\n")
	if !ok {
		t.Fatalf("no note in %.200q", got)
	}
	for _, l := range strings.Split(head+"\n"+tail, "\n") {
		if len(l) != len("ok 000001 - a test that passed") {
			t.Fatalf("partial line %q", l)
		}
	}
	if want := fmt.Sprint(len(text) - len(head) - len(tail)); count != want {
		t.Errorf("says %s left out, want %s", count, want)
	}
}

func TestOutputNeverCutsInsideACharacter(t *testing.T) {
	for _, max := range []int{101, 1000, big} {
		got := streamOutput(max, strings.Repeat("æ日🙂", 60_000)).cut(1000)
		if !utf8.ValidString(got) || !strings.Contains(got, gapText) {
			t.Errorf("max %d: %.60q", max, got)
		}
	}
}

// However the output is split into writes, the result is the same.
func TestEndsBufferChunks(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 300 {
		text := testLines(1, r.Intn(60))
		max := 2 + r.Intn(1500)
		want := streamOutput(max, text)
		var chunks []string
		for rest := text; rest != ""; {
			n := 1 + r.Intn(len(rest))
			chunks = append(chunks, rest[:n])
			rest = rest[n:]
		}
		if got := streamOutput(max, chunks...); got != want {
			t.Fatalf("max %d, %d bytes: differs when split in %d", max, len(text), len(chunks))
		}
		if fits := len(text) <= max/2*2; want.dropped == fits {
			t.Fatalf("max %d, %d bytes: dropped = %v", max, len(text), want.dropped)
		}
	}
}

// Through a real command and tool, with a failing test last.
func TestJSTestLongOutputKeepsFailure(t *testing.T) {
	cleanMachine(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	fakeProgram(t, bin, "npm", "not ok 9999 - login fails", "1")
	c := jsProject(t, map[string]string{"package.json": testScript, "long.txt": testLines(1, 60_000)})
	if err := prependOutput(bin); err != nil {
		t.Fatal(err)
	}
	text, isErr := c.call("js_test", map[string]any{})
	if isErr || !strings.HasPrefix(text, "exit code 1\nok 000001") || !strings.Contains(text, "not ok 9999 - login fails run test") || !strings.Contains(text, gapText) {
		t.Errorf("isErr %v, start %.80q, end %q", isErr, text, text[max(0, len(text)-200):])
	}
}

// prependOutput makes the fake npm in bin print long.txt of the project first.
func prependOutput(bin string) error {
	for name, edit := range map[string][2]string{
		"npm":     {"#!/bin/sh\n", "#!/bin/sh\nwhile IFS= read -r l; do echo \"$l\"; done < long.txt\n"},
		"npm.cmd": {"@echo off\r\n", "@echo off\r\ntype long.txt\r\n"},
	} {
		path := bin + string(os.PathSeparator) + name
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), edit[0], edit[1], 1)), 0o755); err != nil {
			return err
		}
	}
	return nil
}
