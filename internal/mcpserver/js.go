package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ── javascript and typescript ────────────────────────────────────────────────

// maxPackageJSON is the largest package.json that is read.
const maxPackageJSON = 4 << 20

type packageJSON struct {
	PackageManager string         `json:"packageManager"`
	Scripts        map[string]any `json:"scripts"`
}

func readPackageJSON(f io.Reader) (packageJSON, error) {
	var p packageJSON
	data, err := io.ReadAll(io.LimitReader(f, maxPackageJSON))
	if err == nil {
		err = json.Unmarshal(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")), &p)
	}
	return p, err
}

// hasTests reports whether there is a test script, other than the one that
// `npm init` puts there to say that there isn't one.
func (p packageJSON) hasTests() bool {
	script, _ := p.Scripts["test"].(string)
	return strings.TrimSpace(script) != "" && !strings.Contains(script, "no test specified")
}

// HasJSTests reports whether dir has a package.json with a test script.
func HasJSTests(dir string) bool {
	path := filepath.Join(dir, "package.json")
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	p, err := readPackageJSON(f)
	return err == nil && p.hasTests()
}

// packageManager picks the package manager of the project: the one named in
// package.json, else the one whose lock file is there, else npm.
func (s *Server) packageManager(p packageJSON) string {
	name, _, _ := strings.Cut(p.PackageManager, "@")
	switch name {
	case "npm", "pnpm", "yarn", "bun":
		return name
	}
	for _, l := range []struct{ file, manager string }{
		{"pnpm-lock.yaml", "pnpm"},
		{"yarn.lock", "yarn"},
		{"bun.lock", "bun"},
		{"bun.lockb", "bun"},
		{"package-lock.json", "npm"},
		{"npm-shrinkwrap.json", "npm"},
	} {
		if fi, err := s.root.Stat(l.file); err == nil && fi.Mode().IsRegular() {
			return l.manager
		}
	}
	return "npm"
}

func runJSTest(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct{}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	f, err := s.root.Open("package.json")
	if err != nil {
		return errorf("Error: could not open package.json: %v", err)
	}
	defer f.Close()
	p, err := readPackageJSON(f)
	if err != nil {
		return errorf("Error: could not read package.json: %v", err)
	}
	if !p.hasTests() {
		return errorf("Error: package.json has no test script")
	}
	manager := s.packageManager(p)
	env := []string{
		pathEnv(manager, "node"),
		"CI=true", // test runners run once instead of watching for changes
		"NO_COLOR=1",
		"COREPACK_ENABLE_DOWNLOAD_PROMPT=0", // there is no one to answer it
	}
	if manager == "pnpm" {
		// Newer versions can install packages before running a script.
		env = append(env, "npm_config_verify_deps_before_run=false", "pnpm_config_verify_deps_before_run=false")
	}
	return s.run(ctx, 600*time.Second, env, manager, "run", "test")
}
