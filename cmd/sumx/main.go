package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errNoType = errors.New("-type is required (e.g. -type Shape)")

func main() {
	if err := run(os.Args[1:], os.Getenv("GOFILE"), os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sumx:", err)
		os.Exit(1)
	}
}

// run parses args and writes one Match file per -type. gofile is the value of
// $GOFILE, which go:generate sets.
func run(args []string, gofile string, stderr io.Writer) error {
	fs := flag.NewFlagSet("sumx", flag.ContinueOnError)
	fs.SetOutput(stderr)
	typeList := fs.String("type", "", "comma-separated sealed interface names to generate Match for (required)")
	dir := fs.String("dir", "", "package directory to scan; defaults to the directory of $GOFILE, or the current directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *typeList == "" {
		return errNoType
	}

	scanDir := *dir
	if scanDir == "" {
		scanDir = "."
		if gofile != "" {
			scanDir = filepath.Dir(gofile)
		}
	}

	for iface := range strings.SplitSeq(*typeList, ",") {
		iface = strings.TrimSpace(iface)
		if iface == "" {
			continue
		}
		spec, err := parsePackage(scanDir, iface)
		if err != nil {
			return err
		}
		out, err := generate(spec)
		if err != nil {
			return err
		}
		outName := strings.ToLower(iface) + "_match.go"
		if werr := writeFile(scanDir, outName, out); werr != nil {
			return werr
		}
		if _, werr := fmt.Fprintln(stderr, "sumx: wrote", filepath.Join(scanDir, outName)); werr != nil {
			return werr
		}
	}
	return nil
}

// writeFile writes data to name inside dir. The os.Root stops a name such as
// "../x" from writing outside dir. Create applies the umask, so the file gets
// the same mode as any other source file the user creates.
func writeFile(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Create(name)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
