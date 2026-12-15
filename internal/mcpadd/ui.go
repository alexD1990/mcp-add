package mcpadd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// UI handles terminal output and interactive prompts. Yes answers every
// confirmation with yes (for --yes / non-interactive use).
type UI struct {
	in    *bufio.Reader
	out   io.Writer
	color bool
	Yes   bool
}

func NewUI(in io.Reader, out io.Writer, yes bool) *UI {
	return &UI{in: bufio.NewReader(in), out: out, color: useColor(out), Yes: yes}
}

func useColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	if runtime.GOOS == "windows" && os.Getenv("WT_SESSION") == "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func (u *UI) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *UI) Bold(s string) string   { return u.paint("1", s) }
func (u *UI) Dim(s string) string    { return u.paint("2", s) }
func (u *UI) Green(s string) string  { return u.paint("32", s) }
func (u *UI) Yellow(s string) string { return u.paint("33", s) }
func (u *UI) Red(s string) string    { return u.paint("1;31", s) }

func (u *UI) Printf(format string, a ...any) { fmt.Fprintf(u.out, format, a...) }

func (u *UI) Warnf(format string, a ...any) {
	fmt.Fprintf(u.out, "\n%s  %s\n", u.Yellow("⚠"), fmt.Sprintf(format, a...))
}

// readLine prints prompt and reads one line. ok is false on EOF with no input.
func (u *UI) readLine(prompt string) (line string, ok bool) {
	fmt.Fprint(u.out, prompt)
	s, err := u.in.ReadString('\n')
	if err != nil && s == "" {
		fmt.Fprintln(u.out)
		return "", false
	}
	return strings.TrimSpace(s), true
}

// Choose asks the user to pick one of options by number and returns its
// index. Empty input, EOF and --yes give def.
func (u *UI) Choose(question string, options []string, def int) int {
	u.Printf("\n%s\n", question)
	for i, o := range options {
		mark := ""
		if i == def {
			mark = u.Dim(" (default)")
		}
		u.Printf("  %d) %s%s\n", i+1, o, mark)
	}
	if u.Yes {
		return def
	}
	for {
		ans, ok := u.readLine(fmt.Sprintf("Choice [%d]: ", def+1))
		if !ok || ans == "" {
			return def
		}
		if n, err := strconv.Atoi(ans); err == nil && n >= 1 && n <= len(options) {
			return n - 1
		}
	}
}

// Confirm asks a yes/no question. Empty input or EOF gives defaultYes.
func (u *UI) Confirm(question string, defaultYes bool) bool {
	if u.Yes {
		return true
	}
	hint := "[y/N]"
	if defaultYes {
		hint = "[Y/n]"
	}
	for {
		ans, ok := u.readLine(fmt.Sprintf("%s %s ", question, hint))
		if !ok {
			return defaultYes
		}
		switch strings.ToLower(ans) {
		case "":
			return defaultYes
		case "y", "yes", "j", "ja":
			return true
		case "n", "no", "nei":
			return false
		}
	}
}
