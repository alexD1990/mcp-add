package mcpserver

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The apps start the server without a login shell (wsl.exe -e, a desktop
// launcher), so PATH may lack the folders where go, node and friends are
// installed. The functions here look in those folders too.

// systemBinDirs are the usual folders outside the home folder. A variable so
// tests don't find what is installed on the machine.
var systemBinDirs = func() []string {
	if runtime.GOOS == "windows" {
		var dirs []string
		if d := os.Getenv("NVM_SYMLINK"); d != "" { // nvm-windows
			dirs = append(dirs, d)
		}
		if d := os.Getenv("ProgramFiles"); d != "" {
			dirs = append(dirs, filepath.Join(d, "nodejs"))
		}
		return dirs
	}
	return []string{"/usr/local/bin", "/opt/homebrew/bin", "/usr/lib/go/bin", "/snap/bin"}
}

// extraBinDirs are the folders to look in after PATH, in order. Folders that
// don't exist are left out.
func extraBinDirs() []string {
	var dirs []string
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/usr/local/go/bin") // only has Go: before older copies in the home folder
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		in := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
		dirs = append(dirs,
			in("go", "bin"),
			in(".local", "go", "bin"),
			in(".local", "bin"),
			in(".cargo", "bin"),
			in(".volta", "bin"),
		)
		dirs = append(dirs, nvmBinDirs(in(".nvm"))...)
		dirs = append(dirs,
			in(".local", "share", "fnm", "aliases", "default", "bin"),
			in(".local", "share", "mise", "shims"),
			in(".asdf", "shims"),
			in(".bun", "bin"),
			in(".local", "share", "pnpm"),
			in("Library", "pnpm"),
		)
		if m, _ := filepath.Glob(in("sdk", "go*", "bin")); len(m) > 0 {
			dirs = append(dirs, m[len(m)-1])
		}
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("APPDATA"); d != "" {
			dirs = append(dirs, filepath.Join(d, "npm"))
		}
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			dirs = append(dirs, filepath.Join(d, "pnpm"), filepath.Join(d, "Volta", "bin"))
		}
	}
	dirs = append(dirs, systemBinDirs()...)
	return slices.DeleteFunc(dirs, func(d string) bool {
		fi, err := os.Stat(d)
		return err != nil || !fi.IsDir()
	})
}

// nvmBinDirs are the bin folders of the Node versions nvm has installed,
// newest first (v22 before v9, which plain sorting gets wrong).
func nvmBinDirs(nvm string) []string {
	dirs, _ := filepath.Glob(filepath.Join(nvm, "versions", "node", "v*", "bin"))
	version := func(dir string) (v [3]int) {
		name := strings.TrimPrefix(filepath.Base(filepath.Dir(dir)), "v")
		for i, part := range strings.SplitN(name, ".", 3) {
			v[i], _ = strconv.Atoi(part)
		}
		return v
	}
	slices.SortFunc(dirs, func(a, b string) int {
		va, vb := version(a), version(b)
		return cmp.Or(cmp.Compare(vb[0], va[0]), cmp.Compare(vb[1], va[1]), cmp.Compare(vb[2], va[2]))
	})
	return dirs
}

// inWSL reports whether we run inside Windows Subsystem for Linux.
var inWSL = sync.OnceValue(func() bool {
	data, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(data)), "microsoft")
})

// windowsDrives is where WSL mounts the Windows drives. A variable for tests.
var windowsDrives = "/mnt/"

// onWindowsDrive reports whether p is on a Windows drive as WSL mounts them:
// /mnt/c/...
func onWindowsDrive(p string) bool {
	rest, ok := strings.CutPrefix(p, windowsDrives)
	return ok && len(rest) >= 2 && isASCIILetter(rest[0]) && rest[1] == '/'
}

// lookPath returns name if it is on PATH, else the first program called name
// in extraBinDirs, else name (and running it reports it missing). WSL puts
// the Windows PATH after its own; a Windows npm found that way is only used
// when there is no Linux one.
func lookPath(name string) string {
	if strings.ContainsRune(name, '/') || filepath.Base(name) != name {
		return name
	}
	if p, err := exec.LookPath(name); err == nil && !(inWSL() && onWindowsDrive(p)) {
		return name
	}
	for _, d := range extraBinDirs() {
		// With a full path, LookPath tries .exe, .cmd and so on on Windows,
		// and checks that it can be run elsewhere.
		if p, err := exec.LookPath(filepath.Join(d, name)); err == nil {
			return p
		}
	}
	return name
}

// pathEnv is a PATH setting for running the named programs and whatever they
// start in turn: npm, for example, is a script that needs node on PATH. The
// folders of programs that were not found on PATH come first, and
// extraBinDirs last.
func pathEnv(programs ...string) string {
	var dirs []string
	add := func(d string) {
		if d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	for _, name := range programs {
		if p := lookPath(name); p != name {
			add(filepath.Dir(p))
		}
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		add(d)
	}
	for _, d := range extraBinDirs() {
		add(d)
	}
	return "PATH=" + strings.Join(dirs, string(os.PathListSeparator))
}
