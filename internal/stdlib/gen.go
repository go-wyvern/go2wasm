//go:build ignore

// Regenerate portable sources from an installed Go toolchain. Run from the
// repository root with GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/gen.go.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Explicit lists keep architecture-specific files and the system runtime
// out of the bundle. The originals remain available in the pinned GOROOT.
var packages = map[string]string{
	"encoding/json":            "decode encode fold indent scanner stream tables tags",
	"encoding/xml":             "marshal read typeinfo xml",
	"runtime/debug":            "mod",
	"encoding/csv":             "reader writer",
	"encoding/pem":             "pem",
	"go/version":               "version",
	"hash":                     "hash",
	"hash/adler32":             "adler32",
	"hash/crc64":               "crc64",
	"hash/fnv":                 "fnv",
	"internal/gover":           "gover",
	"regexp":                   "backtrack exec onepass regexp",
	"regexp/syntax":            "compile op_string parse perl_groups prog regexp simplify",
	"text/scanner":             "scanner",
	"text/tabwriter":           "tabwriter",
	"time":                     "time format format_rfc3339 zoneinfo zoneinfo_read tzdata/tzdata tzdata/zzipdata",
	"internal/oserror":         "errors",
	"io/fs":                    "fs stat readdir readfile walk sub glob format readlink",
	"os":                       "types env",
	"cmp":                      "cmp",
	"container/list":           "list",
	"container/ring":           "ring",
	"container/heap":           "heap",
	"context":                  "context",
	"log":                      "log",
	"runtime/trace":            "annotation",
	"math/rand":                "rand rng normal exp zipf",
	"flag":                     "flag",
	"encoding":                 "encoding",
	"encoding/base32":          "base32",
	"encoding/base64":          "base64",
	"encoding/ascii85":         "ascii85",
	"encoding/binary":          "binary native_endian_little varint",
	"encoding/hex":             "hex",
	"errors":                   "errors join wrap",
	"internal/bytealg":         "bytealg compare_generic count_generic equal_generic indexbyte_generic lastindexbyte_generic",
	"internal/byteorder":       "byteorder",
	"internal/stringslite":     "strings",
	"internal/strconv":         "atob atoc atof atofeisel atoi ctoa decimal deps ftoa ftoadbox ftoafixed itoa math pow10tab",
	"io":                       "io multi pipe",
	"maps":                     "iter maps",
	"math/cmplx":               "abs asin conj exp isinf isnan log phase polar pow rect sin sqrt tan",
	"path":                     "match path",
	"slices":                   "iter slices sort zsortanyfunc zsortordered",
	"sort":                     "search sort slice zsortinterface zsortfunc",
	"strconv":                  "bytealg isprint number quote",
	"strings":                  "builder clone compare iter reader replace search strings",
	"bytes":                    "buffer bytes iter reader",
	"bufio":                    "bufio scan",
	"sync":                     "oncefunc",
	"sync/atomic":              "type",
	"unicode":                  "casetables digit graphic letter tables",
	"unicode/utf16":            "utf16",
	"crypto/md5":               "md5 md5block md5block_generic",
	"go/ast":                   "ast commentmap directive filter import print resolve scope walk",
	"go/internal/scannerhooks": "hooks",
	"go/scanner":               "errors scanner",
	"go/token":                 "position serialize token tree",
	"internal/filepathlite":    "path path_nonwindows path_unix",
	"io/ioutil":                "ioutil tempfile",
	"math/big":                 "accuracy_string arith arith_decl_pure decimal float floatconv floatmarsh ftoa int intconv intmarsh nat natconv natdiv natmul prime rat ratconv ratmarsh roundingmode_string sqrt",
	"path/filepath":            "match path path_unix symlink symlink_unix",
	"syscall":                  "syscall_js tables_js",
	"testing":                  "allocs",
	"unicode/utf8":             "utf8",
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	if runtime.Version() != "go1.26.0" {
		panic("use GOTOOLCHAIN=go1.26.0")
	}
	for pkg, files := range packages {
		generate(pkg, files)
	}
}

func adapt(path, src string) string {
	patch := func(from, to string) {
		if !strings.Contains(src, from) {
			panic(path + ": missing " + from)
		}
		src = strings.ReplaceAll(src, from, to)
	}
	cut := func(first, last string) {
		i, j := strings.Index(src, first), strings.Index(src, last)
		if i < 0 || j < i {
			panic(path + ": missing range " + first)
		}
		src = src[:i] + src[j:]
	}
	switch path {
	case "crypto/md5/md5":
		// Independent checksum package without the system crypto registry.
		patch(`"crypto"`, "")
		patch(`"crypto/internal/fips140only"`, "")
		patch("fips140only.Enforced()", "fipsRequired()")
		cut("func init() {", "const Size =")
	case "syscall/syscall_js":
		// Use the actual js/wasm errno and signal implementations. A
		// standalone guest has no Node.js process or kernel dirent ABI.
		patch(`errorspkg "errors"`, `"errors"`)
		patch("errorspkg.", "errors.")
		patch(`"internal/strconv"`, `"strconv"`)
		patch(`"unsafe"`, "")
		cut("func direntIno(", "const PathMax")
		cut("const ImplementsGetwd", "func Gettimeofday(")
	case "testing/allocs":
		// The portable test runner only schedules sequential tests.
		cut("if parallelStart.Load()", "defer runtime.GOMAXPROCS")
	case "runtime/debug/mod":
		// The offline compiler has no Go linker module record.
		patch("func modinfo() string", `func modinfo() string { return "" }`)
	case "math/rand/rand":
		// The global source is local to the instance. No runtime_rand
		// import, scheduler lock or GODEBUG hook is available here.
		cut("import (", "type Source interface")
		cut("if lk, ok := r.src.(*lockedSource)", "r.src.Seed(seed)")
		cut("switch src := r.src.(type)", "return read(p, r.src,")
		cut("var globalRandGenerator", "func Int63() int64")
		src = src[:strings.Index(src, "type lockedSource")]
	case "runtime/trace/annotation":
		// The portable trace writer supplies the annotation sinks.
		src = src[:strings.Index(src, "func IsEnabled(")]
	case "context/context":
		patch(`"internal/reflectlite"`, `"reflect"`)
		patch("reflectlite.TypeOf", "reflect.TypeOf")
	case "log/log":
		// The slog bridge uses a package-private hook. Direct log calls
		// still use runtime.Caller for file and line information.
		patch(`"log/internal"`, "")
		cut("func init() {", "func (l *Logger) Print(")
	case "os/types":
		patch(`"syscall"`, "")
		patch("syscall.Getpagesize()", "65536")
	case "os/env":
		cut("import (", "func Expand(")
		src = src[:strings.Index(src, "func Getenv(")]
	case "time/time":
		// The runtime clock is a separate dependency. Calendar conversions
		// and encodings must remain usable in import-free Wasm.
		cut("func Since(", "func (t Time) AddDate(")
		cut("func now()", "func unixTime(")
	case "time/zoneinfo":
		patch(`"syscall"`, "")
		// The guest has no implicit access to /etc/localtime or the host
		// environment. Local defaults to UTC and can be replaced by callers.
		patch("var localLoc Location\nvar localOnce sync.Once", `var localLoc = Location{name: "UTC"}`)
		cut("if l == &localLoc {", "return l\n}")
		cut("var zoneinfo *string", "func LoadLocation(")
		cut("zoneinfoOnce.Do(", "func containsDotDot(")
		patch("func containsDotDot(", `data,err:=loadFromEmbeddedTZData(name)
			if err != nil { return nil,err }
			return LoadLocationFromTZData(name,[]byte(data))
		}
		func containsDotDot(`)
	case "time/zoneinfo_read":
		patch(`"syscall"`, "")
		cut("func registerLoadFromEmbeddedTZData(", "type dataIO struct")
		// Avoid consulting the wall clock just to pre-populate a lookup cache.
		cut("sec, _, _ := runtimeNow()", "return l, nil")
		src = src[:strings.Index(src, "func findZone(")]
	case "time/tzdata/tzdata":
		// Link the toolchain's IANA database only if LoadLocation is used.
		cut("import (", "func get4s(")
		patch(`package tzdata`+"\n", `package time
		import "errors"
		`)
		patch("syscall.ENOENT", `errors.New("unknown time zone " + name)`)
	case "text/scanner/scanner":
		patch(`"os"`, "")
		patch("fmt.Fprintf(os.Stderr, ", "fmt.Printf(")
	case "sort/slice":
		patch(`"internal/reflectlite"`, "")
		patch("(x any, less", "[S ~[]E,E any](x S, less")
		patch("rv := reflectlite.ValueOf(x)", "")
		patch("swap := reflectlite.Swapper(x)", "swap:=func(i,j int){x[i],x[j]=x[j],x[i]}")
		patch("rv.Len()", "len(x)")
	case "internal/bytealg/bytealg":
		cut("import (", "var MaxLen int")
		patch("func MakeNoZero(n int) []byte", "func MakeNoZero(n int) []byte {return make([]byte,n)}")
	case "internal/strconv/deps":
		patch("import \"unsafe\"", "import \"math\"")
		for _, t := range []string{"32", "64"} {
			patch("*(*float"+t+")(unsafe.Pointer(&b))", "math.Float"+t+"frombits(b)")
			patch("*(*uint"+t+")(unsafe.Pointer(&f))", "math.Float"+t+"bits(f)")
		}
	case "maps/maps":
		patch("func clone(m any) any", "")
		patch("return clone(m).(M)", "out:=make(M,len(m));Copy(out,m);return out")
	case "encoding/binary/binary":
		// Keep the fixed-width scalar/slice fast paths, including empty
		// slices. Unsupported dynamic layouts must return an error.
		patch(`"reflect"`, "")
		patch(`"sync"`, "")
		for _, prefix := range []string{"", "0, ", "", "0, ", "nil, "} {
			start := strings.Index(src, "// Fallback to reflect-based")
			end := strings.Index(src[start:], "\n}")
			src = src[:start] + "return " + prefix + `errors.New("encoding/binary: unsupported data type")` + src[start+end:]
		}
		patch("return dataSize(reflect.Indirect(reflect.ValueOf(v)))", "return -1")
		cut("var structSize sync.Map", "func intDataSize(")
		patch("intDataSize(data); n != 0", "intDataSize(data); n >= 0")
		patch("return 0, nil\n}\n\n// ensure", "return -1, nil\n}\n\n// ensure")
	case "errors/wrap":
		cut("import (", "func Unwrap(")
		cut("func As(", "func AsType[")
		patch("reflectlite.TypeOf(target).Comparable()", "comparableError(target)")
	case "strings/builder":
		patch("\"internal/abi\"", "")
		patch("(*Builder)(abi.NoEscape(unsafe.Pointer(b)))", "b")
	}
	return src
}

func generate(pkg, files string) {
	imports := map[string]bool{}
	copyrights := map[string]bool{}
	var decls bytes.Buffer
	for _, file := range strings.Fields(files) {
		path := pkg + "/" + file
		raw, err := os.ReadFile(filepath.Join(runtime.GOROOT(), "src", path+".go"))
		must(err)
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "// Copyright ") {
				copyrights[line] = true
			}
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path+".go", adapt(path, string(raw)), parser.SkipObjectResolution)
		must(err)
		for _, imp := range f.Imports {
			if imp.Name != nil {
				if imp.Name.Name == "_" {
					continue
				}
				panic(path + ": unexpected alias")
			}
			imports[imp.Path.Value] = true
		}
		fmt.Fprintf(&decls, "\n// %s.go\n", file)
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.GenDecl); ok && d.Tok == token.IMPORT {
				continue
			}
			must(format.Node(&decls, fset, decl))
			decls.WriteByte('\n')
		}
	}
	var out bytes.Buffer
	fmt.Fprintln(&out, "//go:build ignore\n\n// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.")
	for _, line := range slices.Sorted(maps.Keys(copyrights)) {
		fmt.Fprintln(&out, line)
	}
	fmt.Fprintln(&out, "// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.")
	fmt.Fprintln(&out, "package", filepath.Base(pkg))
	for _, imp := range slices.Sorted(maps.Keys(imports)) {
		fmt.Fprintln(&out, "import", imp)
	}
	out.Write(decls.Bytes())
	src, err := format.Source(out.Bytes())
	must(err)
	dir := filepath.Join("internal/stdlib/src", pkg)
	must(os.MkdirAll(dir, 0755))
	must(os.WriteFile(filepath.Join(dir, "zportable.go"), src, 0644))
}
