// Command sumx generates a compile-time-exhaustive Match function for a
// sealed sum type. This file holds the parse + emit core; main.go wires the
// CLI.
package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"iter"
	"path/filepath"
	"slices"
	"strings"
)

var (
	errNoGoPackage    = errors.New("no Go package found")
	errIfaceNotFound  = errors.New("sealed interface not found")
	errNoMethods      = errors.New("interface has no (non-embedded) methods to seal on")
	errNoImplementers = errors.New("no types implement the interface")
)

// variant is one concrete type implementing the sealed interface.
type variant struct {
	Name    string // base type name, e.g. "Circle" or "Leaf"
	Pointer bool   // implemented with a pointer receiver -> variant type is *Name
	order   int    // declaration order, for stable output
}

// Type returns the variant's type expression, e.g. "Circle" or "*Leaf".
func (v variant) Type() string {
	if v.Pointer {
		return "*" + v.Name
	}
	return v.Name
}

// param returns the handler parameter name, e.g. "circle" for Circle.
func (v variant) param() string {
	name := lowerFirst(v.Name)
	if isGoKeyword(name) {
		name += "_"
	}
	return name
}

// sumSpec is everything needed to emit one Match function.
type sumSpec struct {
	Package  string
	Iface    string
	Variants []variant
}

// parsePackage parses the non-test .go files in dir that the build tags
// select, locates the sealed interface ifaceName, and collects the package's
// types that implement it.
func parsePackage(dir, ifaceName string) (*sumSpec, error) {
	bp, err := build.ImportDir(dir, 0)
	if err != nil {
		if _, ok := errors.AsType[*build.NoGoError](err); ok {
			return nil, fmt.Errorf("%w in %s: %w", errNoGoPackage, dir, err)
		}
		return nil, fmt.Errorf("parse %s: %w", dir, err)
	}

	// GoFiles is sorted by name, so variant order is deterministic.
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(bp.GoFiles))
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", dir, err)
		}
		files = append(files, f)
	}
	pkgName := bp.Name

	methods, ok := interfaceMethods(files, ifaceName)
	if !ok {
		return nil, fmt.Errorf("%w: %s in %s", errIfaceNotFound, ifaceName, dir)
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("%w: %s", errNoMethods, ifaceName)
	}

	order := typeDeclOrder(files)
	impls := implementers(files, methods)

	var variants []variant
	for name, info := range impls {
		variants = append(variants, variant{
			Name:    name,
			Pointer: info.pointer,
			order:   order[name],
		})
	}
	if len(variants) == 0 {
		return nil, fmt.Errorf("%w: %s in %s", errNoImplementers, ifaceName, dir)
	}
	slices.SortFunc(variants, func(a, b variant) int { return cmp.Compare(a.order, b.order) })

	return &sumSpec{Package: pkgName, Iface: ifaceName, Variants: variants}, nil
}

// typeSpecs yields every top-level type declaration, in file order and then
// source order.
func typeSpecs(files []*ast.File) iter.Seq[*ast.TypeSpec] {
	return func(yield func(*ast.TypeSpec) bool) {
		for _, f := range files {
			for _, decl := range f.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, spec := range gd.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && !yield(ts) {
						return
					}
				}
			}
		}
	}
}

// methods yields every method declaration with a single receiver.
func methods(files []*ast.File) iter.Seq[*ast.FuncDecl] {
	return func(yield func(*ast.FuncDecl) bool) {
		for _, f := range files {
			for _, decl := range f.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if ok && fd.Recv != nil && len(fd.Recv.List) == 1 && !yield(fd) {
					return
				}
			}
		}
	}
}

// interfaceMethods returns the set of method names declared directly on the
// named interface (embedded interfaces are not followed).
func interfaceMethods(files []*ast.File, ifaceName string) (map[string]struct{}, bool) {
	for ts := range typeSpecs(files) {
		if ts.Name.Name != ifaceName {
			continue
		}
		it, ok := ts.Type.(*ast.InterfaceType)
		if !ok {
			return nil, false
		}
		names := map[string]struct{}{}
		for _, m := range it.Methods.List {
			for _, n := range m.Names { // embedded interfaces have no Names
				names[n.Name] = struct{}{}
			}
		}
		return names, true
	}
	return nil, false
}

type implInfo struct {
	got     map[string]struct{}
	pointer bool
}

// implementers returns the package types whose method set covers every name
// in want, along with whether a pointer receiver is required.
func implementers(files []*ast.File, want map[string]struct{}) map[string]implInfo {
	seen := map[string]*implInfo{}
	for fd := range methods(files) {
		if _, isMarker := want[fd.Name.Name]; !isMarker {
			continue
		}
		base, pointer := receiverType(fd.Recv.List[0].Type)
		if base == "" {
			continue
		}
		info := seen[base]
		if info == nil {
			info = &implInfo{got: map[string]struct{}{}}
			seen[base] = info
		}
		info.got[fd.Name.Name] = struct{}{}
		info.pointer = info.pointer || pointer
	}

	out := map[string]implInfo{}
	for name, info := range seen {
		if len(info.got) == len(want) {
			out[name] = *info
		}
	}
	return out
}

// receiverType returns the base type name of a receiver and whether it is a
// pointer receiver.
func receiverType(expr ast.Expr) (string, bool) {
	if star, ok := expr.(*ast.StarExpr); ok {
		if id, ok := star.X.(*ast.Ident); ok {
			return id.Name, true
		}
		return "", false
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name, false
	}
	return "", false
}

// typeDeclOrder maps each top-level type name to its declaration order. The
// files slice is already sorted by filename and each file's Decls are in
// source order, so iterating in sequence is deterministic.
func typeDeclOrder(files []*ast.File) map[string]int {
	order := map[string]int{}
	for ts := range typeSpecs(files) {
		order[ts.Name.Name] = len(order)
	}
	return order
}

// generate renders the Match function and variant set for a spec.
func generate(s *sumSpec) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by \"sumx -type %s\"; DO NOT EDIT.\n\n", s.Iface)
	fmt.Fprintf(&buf, "package %s\n\n", s.Package)
	buf.WriteString("import \"github.com/zkrebbekx/sumx\"\n\n")

	// Variant set.
	fmt.Fprintf(&buf, "// %sVariants is the recorded variant set of %s.\n", s.Iface, s.Iface)
	fmt.Fprintf(&buf, "var %sVariants = sumx.Define[%s](\n", s.Iface, s.Iface)
	for _, v := range s.Variants {
		fmt.Fprintf(&buf, "\t*new(%s),\n", v.Type())
	}
	buf.WriteString(")\n\n")

	// Match function: one positional handler per variant. Adding or removing
	// a variant changes this signature, breaking every call site until
	// updated — that is the compile-time exhaustiveness guarantee.
	fmt.Fprintf(&buf, "// Match%s dispatches v to exactly one handler and returns the result.\n", s.Iface)
	fmt.Fprintf(&buf, "// Adding or removing a %s variant changes this signature, so every call\n", s.Iface)
	buf.WriteString("// site must handle every variant — compile-time exhaustiveness.\n")
	fmt.Fprintf(&buf, "func Match%s[R any](\n\tv %s,\n", s.Iface, s.Iface)
	for _, vr := range s.Variants {
		fmt.Fprintf(&buf, "\t%s func(%s) R,\n", vr.param(), vr.Type())
	}
	buf.WriteString(") R {\n\tswitch x := v.(type) {\n")
	for _, vr := range s.Variants {
		fmt.Fprintf(&buf, "\tcase %s:\n\t\treturn %s(x)\n", vr.Type(), vr.param())
	}
	fmt.Fprintf(&buf, "\tdefault:\n\t\tpanic(\"sumx: unhandled %s variant\")\n\t}\n}\n", s.Iface)

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("gofmt generated source for %s: %w\n%s", s.Iface, err, buf.String())
	}
	return formatted, nil
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func isGoKeyword(s string) bool {
	return token.IsKeyword(s)
}
