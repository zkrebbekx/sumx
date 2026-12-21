package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestRun(t *testing.T) {
	Convey("Given a package with a sealed Shape interface", t, func() {
		dir := writePkg(t, map[string]string{"shape.go": shapeSrc})
		var stderr bytes.Buffer

		Convey("When run with -type and -dir", func() {
			err := run([]string{"-type", "Shape", "-dir", dir}, "", &stderr)

			Convey("Then it writes the Match file into the package", func() {
				So(err, ShouldBeNil)
				root, rootErr := os.OpenRoot(dir)
				So(rootErr, ShouldBeNil)
				defer func() { _ = root.Close() }()
				out, readErr := root.ReadFile("shape_match.go")
				So(readErr, ShouldBeNil)
				So(string(out), ShouldContainSubstring, "func MatchShape[R any](")
				So(stderr.String(), ShouldContainSubstring, "sumx: wrote")
			})
		})

		Convey("When run under go:generate without -dir", func() {
			err := run([]string{"-type", "Shape"}, filepath.Join(dir, "shape.go"), &stderr)

			Convey("Then it scans the folder of $GOFILE", func() {
				So(err, ShouldBeNil)
			})
		})

		Convey("When run without -type", func() {
			err := run([]string{"-dir", dir}, "", &stderr)

			Convey("Then it reports the missing flag", func() {
				So(errors.Is(err, errNoType), ShouldBeTrue)
			})
		})

		Convey("When the interface is not in the package", func() {
			err := run([]string{"-type", "Missing", "-dir", dir}, "", &stderr)

			Convey("Then it reports that the interface is not found", func() {
				So(errors.Is(err, errIfaceNotFound), ShouldBeTrue)
			})
		})

		Convey("When the folder has no Go files", func() {
			err := run([]string{"-type", "Shape", "-dir", t.TempDir()}, "", &stderr)

			Convey("Then it reports that there is no Go package", func() {
				So(errors.Is(err, errNoGoPackage), ShouldBeTrue)
			})
		})

		Convey("When a file is excluded by a build tag", func() {
			So(writeFile(dir, "square.go", []byte("//go:build ignore\n\npackage geo\n\ntype Square struct{}\n\nfunc (Square) sealedShape() {}\n")), ShouldBeNil)
			err := run([]string{"-type", "Shape", "-dir", dir}, "", &stderr)

			Convey("Then its types are not variants", func() {
				So(err, ShouldBeNil)
				root, rootErr := os.OpenRoot(dir)
				So(rootErr, ShouldBeNil)
				defer func() { _ = root.Close() }()
				out, readErr := root.ReadFile("shape_match.go")
				So(readErr, ShouldBeNil)
				So(string(out), ShouldNotContainSubstring, "Square")
			})
		})
	})
}
