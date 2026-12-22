package mcpserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const testScript = `{"scripts": {"test": "vitest"}}`

// cleanMachine hides every program installed on this machine that is not in
// the usual system folders, and gives an empty home folder.
func cleanMachine(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("PATH", t.TempDir())
	oldDirs, oldWSL := systemBinDirs, inWSL
	systemBinDirs = func() []string { return nil }
	inWSL = func() bool { return false }
	t.Cleanup(func() { systemBinDirs, inWSL = oldDirs, oldWSL })
	return home
}

// fakeProgram puts a program in dir that prints label, its arguments and the
// settings js_test makes, and exits with code.
func fakeProgram(t *testing.T, dir, name, label string, code string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file, text := name, "#!/bin/sh\necho \""+label+" $* CI=$CI NO_COLOR=$NO_COLOR COREPACK=$COREPACK_ENABLE_DOWNLOAD_PROMPT PNPM=$pnpm_config_verify_deps_before_run.\"\nexit "+code+"\n"
	if runtime.GOOS == "windows" {
		file, text = name+".cmd", "@echo off\r\necho "+label+" %* CI=%CI% NO_COLOR=%NO_COLOR% COREPACK=%COREPACK_ENABLE_DOWNLOAD_PROMPT% PNPM=%pnpm_config_verify_deps_before_run%.\r\nexit /b "+code+"\r\n"
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func jsProject(t *testing.T, files map[string]string) *client {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return start(t, dir, []string{"js"})
}

func TestHasJSTests(t *testing.T) {
	for content, want := range map[string]bool{
		testScript:                      true,
		"\xEF\xBB\xBF" + testScript:     true,
		`{"scripts": {"test": "  "}}`:   false,
		`{"scripts": {"test": 1}}`:      false,
		`{"scripts": {"build": "tsc"}}`: false,
		`{"scripts": []}`:               false,
		`{}`:                            false,
		`{"scripts": {"test"`:           false,
		`{"scripts": {"test": "echo \"Error: no test specified\" && exit 1"}}`: false,
	} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"package.json": content})
		if got := HasJSTests(dir); got != want {
			t.Errorf("%s: %v, want %v", content, got, want)
		}
	}
	if HasJSTests(t.TempDir()) {
		t.Error("no package.json: want false")
	}
}

func TestJSTestPicksPackageManager(t *testing.T) {
	cleanMachine(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, name := range []string{"npm", "pnpm", "yarn", "bun"} {
		fakeProgram(t, bin, name, name+"-ran", "0")
	}
	for _, tc := range []struct {
		name, pkg, lock, want string
	}{
		{"nothing", testScript, "", "npm"},
		{"npm lock", testScript, "package-lock.json", "npm"},
		{"npm shrinkwrap", testScript, "npm-shrinkwrap.json", "npm"},
		{"pnpm lock", testScript, "pnpm-lock.yaml", "pnpm"},
		{"yarn lock", testScript, "yarn.lock", "yarn"},
		{"bun lock", testScript, "bun.lock", "bun"},
		{"old bun lock", testScript, "bun.lockb", "bun"},
		{"packageManager wins", `{"packageManager": "pnpm@9.1.0+sha512.abc", "scripts": {"test": "x"}}`, "yarn.lock", "pnpm"},
		{"unknown packageManager", `{"packageManager": "../evil@1", "scripts": {"test": "x"}}`, "yarn.lock", "yarn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"package.json": tc.pkg}
			if tc.lock != "" {
				files[tc.lock] = ""
			}
			text, isErr := jsProject(t, files).call("js_test", map[string]any{})
			pnpm := ""
			if tc.want == "pnpm" {
				pnpm = "false"
			}
			want := tc.want + "-ran run test CI=true NO_COLOR=1 COREPACK=0 PNPM=" + pnpm + "."
			if isErr || text != want {
				t.Errorf("got %q %v\nwant %q", text, isErr, want)
			}
		})
	}
}

func TestJSTestFailures(t *testing.T) {
	cleanMachine(t)
	files := map[string]string{"package.json": testScript}
	if text, isErr := jsProject(t, files).call("js_test", map[string]any{}); !isErr || text != "Error: command not found: npm" {
		t.Errorf("npm missing: %q %v", text, isErr)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	fakeProgram(t, bin, "npm", "npm-ran", "3")
	if text, _ := jsProject(t, files).call("js_test", map[string]any{}); !strings.HasPrefix(text, "exit code 3\nnpm-ran run test") {
		t.Errorf("failing tests: %q", text)
	}
	for content, want := range map[string]string{
		`{}`:        "no test script",
		`{"scripts`: "could not read package.json",
	} {
		if text, isErr := jsProject(t, map[string]string{"package.json": content}).call("js_test", map[string]any{}); !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: %q %v", content, text, isErr)
		}
	}
	if text, isErr := jsProject(t, nil).call("js_test", map[string]any{}); !isErr || !strings.Contains(text, "could not open package.json") {
		t.Errorf("no package.json: %q %v", text, isErr)
	}
}

// A program outside PATH, in a folder that only we know to look in.
func TestJSTestFindsProgramsOutsidePath(t *testing.T) {
	home := cleanMachine(t)
	dir := filepath.Join(home, ".volta", "bin")
	if runtime.GOOS == "windows" {
		dir = filepath.Join(home, "AppData", "Roaming", "npm")
	}
	fakeProgram(t, dir, "npm", "found-npm", "0")
	text, isErr := jsProject(t, map[string]string{"package.json": testScript}).call("js_test", map[string]any{})
	if isErr || !strings.HasPrefix(text, "found-npm run test") {
		t.Errorf("%q %v", text, isErr)
	}
}

// npm is a script that starts node through PATH, so finding npm isn't enough.
func TestJSTestPutsNodeOnPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a #! line")
	}
	home := cleanMachine(t)
	t.Setenv("PATH", "/usr/bin:/bin") // for env and sh
	if p, err := exec.LookPath("npm"); err == nil {
		t.Skipf("npm is installed as %s", p)
	}
	for _, v := range []string{"v9.11.2", "v22.3.0", "v22.14.1"} {
		bin := filepath.Join(home, ".nvm", "versions", "node", v, "bin")
		fakeProgram(t, bin, "node", "node-"+v, "0")
		if err := os.WriteFile(filepath.Join(bin, "npm"), []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	text, isErr := jsProject(t, map[string]string{"package.json": testScript}).call("js_test", map[string]any{})
	if isErr || !strings.HasPrefix(text, "node-v22.14.1 ") || !strings.Contains(text, "npm run test") {
		t.Errorf("want the newest node to run npm, got %q %v", text, isErr)
	}
}

func TestOnWindowsDrive(t *testing.T) {
	for p, want := range map[string]bool{
		"/mnt/c/Program Files/nodejs/npm": true,
		"/mnt/D/x":                        true,
		"/mnt/data/npm":                   false,
		"/usr/bin/npm":                    false,
		"/home/me/mnt/c/npm":              false,
	} {
		if got := onWindowsDrive(p); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}

func TestExtraBinDirsWithoutHome(t *testing.T) {
	cleanMachine(t)
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(k, "")
	}
	// Run from a folder that has go/bin: it must not count as ours.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "go", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, d := range extraBinDirs() {
		if !filepath.IsAbs(d) {
			t.Errorf("relative folder %q", d)
		}
	}
}

func TestWSLPrefersLinuxPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("WSL test")
	}
	home := cleanMachine(t)
	inWSL = func() bool { return true } // cleanMachine restores it
	oldDrives := windowsDrives
	windowsDrives = t.TempDir() + "/"
	t.Cleanup(func() { windowsDrives = oldDrives })
	win := filepath.Join(windowsDrives, "c", "nodejs")
	linux := filepath.Join(home, ".volta", "bin")
	fakeProgram(t, win, "npm", "windows-npm", "0")
	t.Setenv("PATH", win)

	run := func() string {
		t.Helper()
		text, _ := jsProject(t, map[string]string{"package.json": testScript}).call("js_test", map[string]any{})
		return text
	}
	if got := run(); !strings.HasPrefix(got, "windows-npm") {
		t.Errorf("only one on Windows: %q", got)
	}
	fakeProgram(t, linux, "npm", "linux-npm", "0")
	if got := run(); !strings.HasPrefix(got, "linux-npm") {
		t.Errorf("one on each side: %q", got)
	}
}
