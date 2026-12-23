// Command notices prints the licenses of everything compiled into our binaries,
// to ship beside them: most ask for exactly that. Run it from the repo root:
//
//	go run ./internal/notices > THIRD_PARTY_NOTICES.txt
//
// It covers every system and CPU we release for at once, since a few modules are
// only used on some. A module without a license file is an error, not a gap.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// targets are what release.yml builds for.
var targets = []string{"linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64", "darwin/amd64", "darwin/arm64"}

var licenseFile = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice|patents)([.-].*)?$`)

// module is a dependency and where its source is.
type module struct{ path, version, dir string }

func main() {
	w := bufio.NewWriter(os.Stdout)
	err := run(w, "./cmd/...")
	if err = errors.Join(err, w.Flush()); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(w io.Writer, pkgs string) error {
	mods, err := modules(pkgs)
	if err != nil {
		return err
	}
	goroot, err := goLicenseDir()
	if err != nil {
		return err
	}
	mods = append([]module{{"The Go standard library and runtime", strings.TrimPrefix(runtime.Version(), "go"), goroot}}, mods...)
	_, _ = fmt.Fprintln(w, "questwright itself is under the AGPL-3.0: see LICENSE. It's built with the\nsoftware below, under the licenses that follow each name.")
	for _, m := range mods {
		if err := write(w, m); err != nil {
			return err
		}
	}
	return nil
}

func write(w io.Writer, m module) error {
	files, err := os.ReadDir(m.dir)
	if err != nil {
		return err
	}
	found := false
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) == ".go" || !licenseFile.MatchString(f.Name()) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(m.dir, f.Name()))
		if err != nil {
			return err
		}
		found = true
		text = bytes.TrimSpace(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")))
		_, _ = fmt.Fprintf(w, "\n%s\n%s %s (%s)\n%[1]s\n\n%[5]s\n", strings.Repeat("=", 78), m.path, m.version, f.Name(), text)
	}
	if !found {
		return fmt.Errorf("%s %s has no license file in %s", m.path, m.version, m.dir)
	}
	return nil
}

// modules lists every module outside this one that pkgs need on any target.
func modules(pkgs string) ([]module, error) {
	seen := map[module]bool{}
	for _, t := range targets {
		goos, goarch, _ := strings.Cut(t, "/")
		cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", pkgs)
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", t, err)
		}
		for line := range strings.Lines(string(out)) {
			if f := strings.Split(strings.TrimSpace(line), "\t"); len(f) == 3 {
				seen[module{f[0], f[1], f[2]}] = true
			}
		}
	}
	mods := make([]module, 0, len(seen))
	for m := range seen {
		mods = append(mods, m)
	}
	slices.SortFunc(mods, func(a, b module) int { return cmp.Compare(a.path, b.path) })
	return mods, nil
}

// goLicenseDir is where Go's own license is: GOROOT, or above it with Homebrew.
func goLicenseDir() (string, error) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOROOT: %w", err)
	}
	root, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return "", err
	}
	for _, dir := range []string{root, filepath.Dir(root)} {
		if _, err := os.Stat(filepath.Join(dir, "LICENSE")); err == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("no LICENSE in Go's own directory, %s", root)
}
