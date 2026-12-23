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
	"crypto/dsa":                                 "dsa",
	"crypto/elliptic":                            "elliptic nistec params",
	"crypto/ecdh":                                "ecdh nist x25519",
	"crypto/ecdsa":                               "ecdsa ecdsa_legacy notboring",
	"crypto/ed25519":                             "ed25519",
	"crypto/mlkem":                               "mlkem",
	"crypto/mlkem/mlkemtest":                     "mlkemtest",
	"crypto/hpke":                                "aead aead_fips140v1.26 hpke kdf kem pq",
	"crypto/internal/fips140/mlkem":              "field mlkem1024 mlkem768 cast",
	"golang.org/x/crypto/chacha20":               "chacha_generic chacha_noasm xor",
	"golang.org/x/crypto/chacha20poly1305":       "chacha20poly1305 chacha20poly1305_generic chacha20poly1305_noasm fips140only_go1.26 xchacha20poly1305",
	"golang.org/x/crypto/internal/alias":         "alias",
	"golang.org/x/crypto/internal/poly1305":      "mac_noasm poly1305 sum_generic",
	"crypto/internal/boring":                     "doc notboring",
	"crypto/internal/boring/bbig":                "big",
	"crypto/internal/fips140/nistec":             "nistec p224 p224_sqrt p256 p256_ordinv_noasm p256_table p384 p521",
	"crypto/internal/fips140/nistec/fiat":        "p224 p224_fiat64 p224_invert p256 p256_fiat64 p256_invert p384 p384_fiat64 p384_invert p521 p521_fiat64 p521_invert",
	"crypto/internal/fips140/ecdh":               "ecdh cast",
	"crypto/internal/fips140/ecdsa":              "ecdsa ecdsa_noasm hmacdrbg cast",
	"crypto/internal/fips140/ed25519":            "ed25519 cast",
	"crypto/internal/fips140/edwards25519":       "doc edwards25519 scalar scalar_fiat scalarmult tables",
	"crypto/internal/fips140/edwards25519/field": "fe fe_amd64_noasm fe_generic",
	"crypto/internal/fips140/bigmod":             "nat nat_noasm",
	"golang.org/x/crypto/cryptobyte":             "asn1 builder string",
	"golang.org/x/crypto/cryptobyte/asn1":        "asn1",
	"expvar":                                     "expvar",
	"log/syslog":                                 "doc syslog syslog_unix",

	"runtime/metrics":                "description doc histogram sample value",
	"go/importer":                    "importer",
	"go/internal/srcimporter":        "srcimporter",
	"go/build":                       "build doc gc read",
	"internal/goroot":                "gc",
	"internal/platform":              "supported zosarch",
	"internal/syslist":               "syslist",
	"crypto/rsa":                     "fips notboring pkcs1v15 rsa",
	"crypto/x509":                    "cert_pool constraints oid parser pem_decrypt pkcs1 pkcs8 root root_unix root_wasm sec1 verify x509 x509_string",
	"crypto/tls":                     "alert auth cache cipher_suites common common_string conn defaults defaults_fips140 ech handshake_client handshake_client_tls13 handshake_messages handshake_server handshake_server_tls13 key_agreement key_schedule prf quic ticket tls",
	"crypto/tls/internal/fips140tls": "fipstls",
	"crypto/internal/fips140/rsa":    "cast keygen pkcs1v15 pkcs1v22 rsa",
	"crypto/internal/fips140/tls12":  "cast tls12",
	"crypto/internal/fips140/tls13":  "cast tls13",
	"crypto/x509/pkix":               "pkix",
	"net/textproto":                  "header pipeline reader textproto writer",
	"net/mail":                       "message",
	"reflect":                        "iter",
	"internal/abi":                   "symtab escape",
	"weak":                           "doc pointer",
	"archive/tar":                    "common format reader strconv writer",
	"archive/zip":                    "reader register struct writer",
	"go/types":                       "alias api api_predicates array assignments basic builtins call chan check const context conversions cycles decl errors errsupport eval expr exprstring format gccgosizes gcsizes generate index infer initorder instantiate interface iter labels literals lookup map methodset mono named object objset operand package pointer predicates range recording resolver return scope scope2 selection signature sizes slice stmt struct subst termlist tuple type typelists typeparam typeset typestring typeterm typexpr under unify union universe util validtype version",
	"internal/nettrace":              "nettrace",
	"mime/multipart":                 "formdata multipart writer",
	"net":                            "net ip iprawsock ipsock mac parse pipe port tcpsock",
	"net/http":                       "client clone cookie header http jar mapping method pattern request response responsecontroller routing_index routing_tree server servemux121 sniff status transfer",
	"net/http/cookiejar":             "jar punycode",
	"net/http/cgi":                   "child host",
	"net/http/fcgi":                  "child fcgi",
	"net/smtp":                       "auth smtp",
	"net/http/httptest":              "httptest recorder",
	"net/http/httptrace":             "trace",
	"net/http/httputil":              "dump httputil persist",
	"net/http/internal":              "chunked",
	"net/http/internal/ascii":        "print",
	"net/http/internal/httpguts":     "guts httplex punycode",
	"net/http/pprof":                 "pprof",
	"internal/profile":               "encode filter graph merge profile proto prune",
	"net/rpc":                        "client server debug",
	"net/rpc/jsonrpc":                "client server",
	"net/netip":                      "netip uint128",
	"net/url":                        "encoding_table url",
	"text/template":                  "doc exec funcs helper option template",
	"html/template":                  "attr attr_string content context css delim_string doc element_string error escape html js jsctx_string state_string template transition url urlpart_string",
	"debug/gosym":                    "pclntab symtab",
	"compress/bzip2":                 "bit_reader bzip2 huffman move_to_front",
	"compress/flate":                 "deflate deflatefast dict_decoder huffman_bit_writer huffman_code inflate token",
	"compress/gzip":                  "gunzip gzip",
	"compress/lzw":                   "reader writer",
	"compress/zlib":                  "reader writer",
	"crypto":                         "crypto",
	"database/sql/driver":            "driver types",
	"debug/dwarf":                    "attr_string buf class_string const entry line open tag_string type typeunit unit",
	"debug/macho":                    "fat file macho reloctype reloctype_string",
	"debug/pe":                       "file pe section string symbol",
	"debug/plan9obj":                 "file plan9obj",
	"debug/elf":                      "elf file reader",
	"embed":                          "embed",
	"encoding/asn1":                  "asn1 common marshal",
	"encoding/gob":                   "dec_helpers decode decoder doc enc_helpers encode encoder error type",
	"go/build/constraint":            "expr vers",
	"go/constant":                    "kind_string value",
	"go/doc":                         "comment doc example exports filter reader synopsis",
	"go/doc/comment":                 "doc html markdown parse print std text",
	"go/format":                      "format internal",
	"go/parser":                      "interface parser resolver",
	"go/printer":                     "comment gobuild nodes printer",
	"hash/crc32":                     "crc32 crc32_generic crc32_otherarch gen",
	"html":                           "entity escape",
	"image":                          "format geom image names ycbcr",
	"image/color":                    "color ycbcr",
	"image/color/palette":            "generate palette",
	"image/draw":                     "draw",
	"image/gif":                      "reader writer",
	"image/internal/imageutil":       "imageutil impl",
	"image/jpeg":                     "dct huffman reader scan writer",
	"image/png":                      "paeth reader writer",
	"index/suffixarray":              "sais sais2 suffixarray",
	"internal/fmtsort":               "sort",
	"internal/goversion":             "goversion",
	"internal/lazyregexp":            "lazyre",
	"internal/saferio":               "io",
	"internal/types/errors":          "code_string codes",
	"internal/xcoff":                 "ar file xcoff",
	"internal/zstd":                  "bits block fse huff literals window xxhash zstd",
	"mime":                           "encodedword grammar mediatype type type_unix",
	"mime/quotedprintable":           "reader writer",
	"structs":                        "doc hostlayout",
	"testing/fstest":                 "mapfs testfs",
	"testing/iotest":                 "logger reader writer",
	"testing/quick":                  "quick",
	"text/template/parse":            "lex node parse",
	"debug/buildinfo":                "buildinfo",
	"encoding/json":                  "decode encode fold indent scanner stream tables tags",
	"encoding/xml":                   "marshal read typeinfo xml",
	"runtime/debug":                  "mod",
	"encoding/csv":                   "reader writer",
	"encoding/pem":                   "pem",
	"go/version":                     "version",
	"hash":                           "hash",
	"hash/adler32":                   "adler32",
	"hash/crc64":                     "crc64",
	"hash/fnv":                       "fnv",
	"internal/gover":                 "gover",
	"regexp":                         "backtrack exec onepass regexp",
	"regexp/syntax":                  "compile op_string parse perl_groups prog regexp simplify",
	"text/scanner":                   "scanner",
	"text/tabwriter":                 "tabwriter",
	"time":                           "time format format_rfc3339 zoneinfo zoneinfo_read",
	"internal/oserror":               "errors",
	"io/fs":                          "fs stat readdir readfile walk sub glob format readlink",
	"os":                             "types env",
	"cmp":                            "cmp",
	"container/list":                 "list",
	"container/ring":                 "ring",
	"container/heap":                 "heap",
	"context":                        "context",
	"log":                            "log",
	"runtime/trace":                  "annotation",
	"math/rand":                      "rand rng normal exp zipf",
	"flag":                           "flag",
	"encoding":                       "encoding",
	"encoding/base32":                "base32",
	"encoding/base64":                "base64",
	"encoding/ascii85":               "ascii85",
	"encoding/binary":                "binary native_endian_little varint",
	"encoding/hex":                   "hex",
	"errors":                         "errors join wrap",
	"internal/bytealg":               "bytealg compare_generic count_generic equal_generic indexbyte_generic lastindexbyte_generic",
	"internal/byteorder":             "byteorder",
	"internal/stringslite":           "strings",
	"internal/strconv":               "atob atoc atof atofeisel atoi ctoa decimal deps ftoa ftoadbox ftoafixed itoa math pow10tab",
	"io":                             "io multi pipe",
	"maps":                           "iter maps",
	"math/cmplx":                     "abs asin conj exp isinf isnan log phase polar pow rect sin sqrt tan",
	"path":                           "match path",
	"slices":                         "iter slices sort zsortanyfunc zsortordered",
	"sort":                           "search sort slice zsortinterface zsortfunc",
	"strconv":                        "bytealg isprint number quote",
	"strings":                        "builder clone compare iter reader replace search strings",
	"bytes":                          "buffer bytes iter reader",
	"bufio":                          "bufio scan",
	"sync":                           "oncefunc",
	"sync/atomic":                    "type",
	"unicode":                        "casetables digit graphic letter tables",
	"unicode/utf16":                  "utf16",
	"crypto/aes":                     "aes",
	"crypto/cipher":                  "cbc cfb cipher ctr gcm io ofb",
	"crypto/des":                     "block cipher const",
	"crypto/hkdf":                    "hkdf",
	"crypto/hmac":                    "hmac",
	"crypto/md5":                     "md5 md5block md5block_generic",
	"crypto/pbkdf2":                  "pbkdf2",
	"crypto/rand":                    "rand text util",
	"crypto/rc4":                     "rc4",
	"crypto/sha1":                    "sha1 sha1block sha1block_generic",
	"crypto/sha256":                  "sha256",
	"crypto/sha3":                    "sha3",
	"crypto/sha512":                  "sha512",
	"crypto/subtle":                  "constant_time dit xor",

	"crypto/internal/constanttime":    "constant_time",
	"crypto/internal/fips140hash":     "hash",
	"crypto/internal/fips140only":     "fips140only",
	"crypto/internal/fips140/aes":     "aes aes_generic aes_noasm cbc cbc_noasm const ctr ctr_noasm",
	"crypto/internal/fips140/aes/gcm": "cmac ctrkdf gcm gcm_generic gcm_noasm gcm_nonces ghash",
	"crypto/internal/fips140/alias":   "alias",
	"crypto/internal/fips140/hkdf":    "hkdf",
	"crypto/internal/fips140/hmac":    "hmac",
	"crypto/internal/fips140/pbkdf2":  "pbkdf2",
	"crypto/internal/fips140/sha256":  "sha256 sha256block sha256block_noasm",
	"crypto/internal/fips140/sha3":    "hashes keccakf sha3 sha3_noasm shake",
	"crypto/internal/fips140/sha512":  "sha512 sha512block sha512block_noasm",
	"crypto/internal/fips140/subtle":  "constant_time xor xor_generic",
	"crypto/internal/rand":            "rand",
	"crypto/internal/randutil":        "randutil",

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
	"testing/cryptotest":       "rand",
	"testing/synctest":         "synctest",
	"unicode/utf8":             "utf8",
	"internal/chacha8rand":     "chacha8 chacha8_generic",
	"math/rand/v2":             "rand chacha8 pcg normal exp zipf",
	"database/sql":             "sql ctxutil convert",
	"log/internal":             "internal",
	"log/slog":                 "attr handler json_handler level logger multi_handler record text_handler value",
	"log/slog/internal":        "ignorepc",
	"log/slog/internal/buffer": "buffer",
	"os/user":                  "listgroups_unix lookup lookup_stubs lookup_unix user",
	"plugin":                   "plugin plugin_stubs",
	"testing/slogtest":         "slogtest",
	"time/tzdata":              "tzdata zzipdata",
	"hash/maphash":             "maphash maphash_purego",
	"os/signal":                "signal signal_unix",
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// Keep the portable net interfaces, address parsers, errors and net.Pipe.
// The platform socket drivers and DNS resolvers do not exist in the guest.
func adaptNet(path, src string) string {
	part := func(first, end string) string {
		_, rest, ok := strings.Cut(src, first)
		text, _, found := strings.Cut(rest, end)
		if !ok || !found {
			panic(path + ": missing declaration range " + first + " to " + end)
		}
		return first + text + "\n"
	}
	omit := func(first, end string) string {
		return strings.Replace(src, strings.TrimSuffix(part(first, end), "\n"), "", 1)
	}
	switch path {
	case "net/iprawsock":
		return "package net\n" + part("type IPAddr struct", "func ResolveIPAddr(")
	case "net/textproto/reader":
		// Expose the same bounded reader multipart normally reaches by go:linkname.
		return strings.ReplaceAll(src, "readMIMEHeader(", "ReadMIMEHeaderLimit(")
	case "mime/multipart/multipart":
		return strings.ReplaceAll(src, "readMIMEHeader(", "textproto.ReadMIMEHeaderLimit(")
	case "net/rpc/client":
		// Keep connections and codecs independent of HTTP CONNECT.
		src = strings.Replace(src, `"net/http"`, "", 1)
		return omit("func DialHTTP(", "func Dial(")
	case "net/rpc/debug":
		return "package rpc\n" + part("var debugLog =", "\n")
	case "net/rpc/server":
		return strings.Replace(src[:strings.Index(src, "var connected =")], `"net/http"`, "", 1)
	case "net/http/internal/httpguts/httplex":
		src = strings.Replace(src, `"golang.org/x/net/idna"`, "", 1)
		return strings.Replace(src, "idna.ToASCII(", "toASCII(", 1)
	case "net/http/httputil/dump":
		// DumpRequestOut runs a real Transport, unlike DumpRequest and DumpResponse.
		src = omit("type dumpConn struct", "func valueOrDefault(")
		src = strings.Replace(src, `"net/url"`, "", 1)
		return strings.Replace(src, `"time"`, "", 1)
	case "net/http/transfer":
		// There is no network transport wrapping requests for retries.
		src = omit("if r, ok := t.Body.(*readTrackingBody);", "return t.Body")
		src = omit("if r, ok := r.(*readTrackingBody);", "return false")
	case "net/http/request", "net/http/response":
		if path == "net/http/request" {
			src = strings.Replace(src, `"golang.org/x/net/idna"`, "", 1)
			src = omit("func idnaASCII(", "func removeZone(")
		}
	case "net/http/client":
		// Keep the upstream client policy over application-supplied transports.
		// The portable package supplies its own default transport and timeout
		// helpers without linking the native TCP, HTTP/2, or TLS stacks.
		src = strings.Replace(src, `"reflect"`, "", 1)
		src = omit("func knownRoundTripperImpl(", "// setRequestCancel")
		src = strings.Replace(src, "knownTransport := knownRoundTripperImpl(rt, req)", "knownTransport := false", 1)
	case "net/http/pprof/pprof":
		// The portable HTTP package runs handlers over caller-owned transports;
		// it has no listener or *http.Server write deadline to extend.
		src = omit("func configureWriteDeadline(", "func serveError(")
		src = strings.ReplaceAll(src, "configureWriteDeadline(w, r, float64(sec))", "")
		src = strings.ReplaceAll(src, "configureWriteDeadline(w, r, sec)", "")
		src = strings.ReplaceAll(src, `"internal/goexperiment"`, "")
		src = strings.ReplaceAll(src, "goexperiment.GoroutineLeakProfile", "false")
		// Profiles unsupported by the runtime return an explicit HTTP error
		// before any body is written instead of an empty successful download.
		src = strings.Replace(src, "p.WriteTo(w, debug)", `var buf bytes.Buffer
		if err := p.WriteTo(&buf, debug); err != nil {
			serveError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Write(buf.Bytes())`, 1)
	case "net/http/server":
		// The handler, ServeMux and middleware logic has no dependency on
		// a host listener. Omit the HTTP server and its network operations.
		return "package http\nimport (\"net\"; \"path\"; \"runtime\")\n" +
			part("var (", "\n)") + ")\n" +
			part("type Handler interface", "var (") +
			part("type readResult struct", "\n}") + "}\n" +
			part("const copyBufPoolSize =", "func bufioWriterPool(") +
			part("const TrailerPrefix =", "\n") +
			part("const TimeFormat =", "\n") +
			part("const maxPostHandlerReadBytes =", "\n") +
			part("func foreachHeaderElement(", "func writeStatusLine(") +
			part("type HandlerFunc func(", "func Serve(l ") +
			part("func MaxBytesHandler(", "\n}") + "}\n"
	case "net/net":
		return "package net\nimport \"time\"\n" +
			part("type Addr interface", "type conn struct") +
			part("type PacketConn interface", "var listenerBacklogCache") +
			part("type Listener interface", "// Various errors contained") +
			part("type OpError struct", "var (") +
			part("type ParseError struct", "var errTimeout")
	case "net/ipsock":
		return "package net\nimport \"internal/bytealg\"\n" +
			part("func SplitHostPort(", "func (r *Resolver) internetAddrList")
	case "net/parse":
		return "package net\n" + part("const big =", "func hasUpperCase(")
	case "net/tcpsock":
		return "package net\nimport \"internal/strconv\"\nimport \"net/netip\"\n" +
			part("type TCPAddr struct", "func ResolveTCPAddr(") +
			part("func TCPAddrFromAddrPort(", "type TCPConn struct")
	}
	return strings.ReplaceAll(src, `"golang.org/x/net/http/httpguts"`, `"net/http/internal/httpguts"`)
}

func main() {
	if runtime.Version() != "go1.26.0" {
		panic("use GOTOOLCHAIN=go1.26.0")
	}
	for _, pkg := range os.Args[1:] {
		if _, ok := packages[pkg]; !ok && pkg != "internal/reflecthash" {
			panic("unknown package " + pkg)
		}
	}
	for pkg, files := range packages {
		if len(os.Args) > 1 && !slices.Contains(os.Args[1:], pkg) {
			continue
		}
		generate(pkg, files)
	}
	if len(os.Args) == 1 || slices.Contains(os.Args[1:], "internal/reflecthash") || slices.Contains(os.Args[1:], "crypto/internal/fips140/sha256") {
		generateReflectHash()
	}
}

// Keep the standard SHA-256 core as a leaf: the public crypto package reaches
// errors, whose portable implementation depends on reflect. Type metadata
// hashing must not introduce that import cycle.
func generateReflectHash() {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "internal/stdlib/src/crypto/internal/fips140/sha256/zportable.go", nil, 0)
	must(err)
	var out bytes.Buffer
	out.WriteString("//go:build ignore\n\n// Code generated from Go 1.26.0 crypto/internal/fips140/sha256. DO NOT EDIT.\n// Copyright 2009 The Go Authors. All rights reserved.\n// See internal/stdlib/LICENSE.go.txt.\n// This leaf reuses the standard SHA-256 implementation for Go type identity\n// without importing errors, io, or reflect.\npackage reflecthash\nimport (\"math/bits\"; \"internal/byteorder\")\n")
	for _, decl := range f.Decls {
		keep := false
		switch d := decl.(type) {
		case *ast.GenDecl:
			keep = d.Tok == token.CONST
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					keep = keep || s.Name.Name == "Digest"
				case *ast.ValueSpec:
					for _, name := range s.Names {
						keep = keep || name.Name == "_K"
					}
				}
			}
		case *ast.FuncDecl:
			keep = slices.Contains([]string{"Reset", "Write", "checkSum", "blockGeneric", "block"}, d.Name.Name)
		}
		if keep {
			must(format.Node(&out, fset, decl))
			out.WriteByte('\n')
		}
	}
	out.WriteString("\nfunc Sum256(data []byte) [32]byte { var d Digest; d.Reset(); d.Write(data); return d.checkSum() }\n")
	source, err := format.Source(out.Bytes())
	must(err)
	dir := "internal/stdlib/src/internal/reflecthash"
	must(os.MkdirAll(dir, 0755))
	must(os.WriteFile(filepath.Join(dir, "zportable.go"), source, 0644))
}

func adapt(path, src string) string {
	src = adaptHash(path, src)
	src = adaptNet(path, src)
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
	if strings.HasPrefix(path, "internal/chacha8rand/") || strings.HasPrefix(path, "math/rand/v2/") {
		adaptRandV2(path, patch, cut)
		return src
	}
	if strings.HasPrefix(path, "os/signal/") {
		if path == "os/signal/signal_unix" {
			src = src[:strings.Index(src, "func enableSignal(")]
		}
		adaptSignals(path, patch, cut)
		return src
	}
	switch path {
	case "internal/filepathlite/path":
		patch(`func Clean(path string) string {`, `func Clean(path string) string {
 if alreadyClean(path) { return path }
`)
	case "hash/maphash/maphash":
		// EscapeNonString is a compiler hint. Go2wasm already keeps
		// addressable objects on the non-moving linear heap.
		patch(`"internal/abi"`, "")
		patch("abi.EscapeNonString(v)", "")
		patch("abi.EscapeNonString(x)", "")
	case "runtime/metrics/description":
		patch(`import "internal/godebugs"`, "")
		src = src[:strings.Index(src, "var allDesc =")]
	case "runtime/metrics/sample":
		cut("import (", "type Sample struct")
		src = src[:strings.Index(src, "func runtime_readMetrics(")]
	case "go/build/build":
		// Use the standard Go source and file selection rules for js/wasm.
		patch("c.Compiler = runtime.Compiler", `c.Compiler = "gc"`)
	case "go/importer/importer":
		// The module can read Go source from its virtual filesystem but
		// cannot run the host toolchain or consume native export data.
		cut(`"go/internal/gccgoimporter"`, `"go/internal/srcimporter"`)
		cut(`case "gc":`, `case "source":`)
		patch(`"runtime"`, "")
		patch("For(runtime.Compiler, nil)", `For("source", nil)`)
		src = src[:strings.Index(src, "type gcimports struct")]
	case "go/internal/srcimporter/srcimporter":
		patch(`"strings"`, "")
		patch(`"os/exec"`, "")
		cut("if len(bp.CgoFiles) > 0 {", "pkg, err = conf.Check(")
		patch("pkg, err = conf.Check(", "if len(bp.CgoFiles) > 0 { return nil, fmt.Errorf(\"cgo unavailable in Wasm\") }\n pkg, err = conf.Check(")
		cut("func (p *Importer) cgo(", "func (p *Importer) absPath(")
		src = src[:strings.Index(src, "//go:linkname setUsesCgo")]
	case "internal/abi/symtab":
		// debug/gosym only needs the serialized PC/line table magic constants.
		src = src[:strings.Index(src, "CurrentPCLnTabMagic = Go120PCLnTabMagic")+len("CurrentPCLnTabMagic = Go120PCLnTabMagic")] + "\n)\n"
	case "reflect/iter":
		patch("canRangeFunc(v.abiType())", "v.typ.iterator(1)")
		patch("canRangeFunc2(v.abiType())", "v.typ.iterator(2)")
		patch(".kind()", ".Kind()")
	case "net/url/url":
		// A linkname alias for non-Go callers, not a Go package API.
		patch("func badSetPath(*URL, string) error", "")
	case "syscall/syscall_js":
		// Share the js/wasm signal type with os without an import cycle.
		cut("type Signal int", "const (\n\tStdin")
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
	case "os/types":
		patch(`"syscall"`, "")
		patch("syscall.Getpagesize()", "65536")
	case "os/env":
		cut("import (", "func Expand(")
		src = src[:strings.Index(src, "func Getenv(")]
	case "time/time":
		patch(`func (t Time) UnixNano() int64 {`, `func (t Time) UnixNano() int64 {
if t.wall&hasMonotonic==0 {
    return (t.ext+internalToUnix)*1e9+int64(t.wall)
}`)
		patch(`func (t Time) Before(u Time) bool {`, `func (t Time) Before(u Time) bool {
if (t.wall|u.wall)&hasMonotonic==0 {
    return t.ext<u.ext || t.ext==u.ext && t.wall<u.wall
}`)
		// Same-sign seconds subtract without overflow. Leave the boundary
		// second and all cases requiring saturation to the upstream check.
		patch("d := Duration(t.sec()-u.sec())*Second + Duration(t.nsec()-u.nsec())", `ts, us := t.sec(), u.sec()
		ds := ts-us
		d := Duration(ds)*Second + Duration(t.nsec()-u.nsec())
		const limit = int64(maxDuration/Second)
		if ts^us >= 0 && -limit < ds && ds < limit { return d }`)
		// The runtime clock is a separate dependency. Calendar conversions
		// and encodings must remain usable in import-free Wasm.
		cut("func Since(", "func (t Time) AddDate(")
		cut("func now()", "func unixTime(")
	case "time/zoneinfo":
		patch(`"syscall"`, `"time/tzdata"`)
		// The guest has no implicit access to /etc/localtime or the host
		// environment. Local defaults to UTC and can be replaced by callers.
		patch("var localLoc Location\nvar localOnce sync.Once", `var localLoc = Location{name: "UTC"}`)
		cut("if l == &localLoc {", "return l\n}")
		cut("var zoneinfo *string", "func LoadLocation(")
		cut("zoneinfoOnce.Do(", "func containsDotDot(")
		patch("func containsDotDot(", `data,err:=tzdata.LoadFromEmbeddedTZData(name)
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
		// Keep the toolchain's database available to time.LoadLocation
		// without a host file system or go:linkname registration.
		cut("import (", "func get4s(")
		patch(`package tzdata`+"\n", `package tzdata
		import "errors"
		`)
		patch("func loadFromEmbeddedTZData(", "func LoadFromEmbeddedTZData(")
		patch("syscall.ENOENT", `errors.New("unknown time zone " + name)`)
	case "text/scanner/scanner":
		patch(`"os"`, "")
		patch("fmt.Fprintf(os.Stderr, ", "fmt.Printf(")
	case "math/big/rat":
		// SetFloat64 has already removed every common power of two.
		// A positive shift leaves an odd mantissa; otherwise the
		// denominator is one. The zero mantissa also ends at shift zero.
		patch(`z.b.Set(intOne)
	if shift > 0 {
		z.b.Lsh(&z.b, uint(shift))
	} else {
		z.a.Lsh(&z.a, uint(-shift))
	}
	return z.norm()`, `if shift >= 0 && shift < 64 {
		z.b.SetUint64(uint64(1)<<uint(shift))
	} else {
		z.b.Set(intOne)
		if shift > 0 {
			z.b.Lsh(&z.b, uint(shift))
		} else {
			z.a.Lsh(&z.a, uint(-shift))
		}
	}
	return z`)
		// Small integer pairs fit exactly in binary64. Division rounds
		// once. Even a non-reduced fraction is exact iff the numerator
		// contains all odd factors of the denominator.
		patch("func (x *Rat) Float64() (f float64, exact bool) {", `func (x *Rat) Float64() (f float64, exact bool) {
			if x.a.BitLen()<=53 && x.b.BitLen()<=53 && len(x.b.abs)>0 {
				n,d:=x.a.Uint64(),x.b.Uint64()
				f=float64(n)/float64(d)
				if x.a.neg { f = -f }
				if d&(d-1)==0 {return f,true}
				for d&1==0 {d>>=1}
				return f,n%d==0
			}`)
		// Positive machine-word fractions need no arbitrary-precision
		// temporaries to reduce their numerator and denominator.
		patch("func (z *Rat) SetFrac64(a, b int64) *Rat {", `func (z *Rat) SetFrac64(a, b int64) *Rat {
			if a>0 && b>0 {
				x,y:=a,b
				for y!=0 {x,y=y,x%y}
				z.a.SetInt64(a/x)
				z.b.SetInt64(b/x)
				return z
			}`)
	case "go/constant/value":
		// A decimal point and at most 18 digits fit in a signed word,
		// including the denominator. These exponents are safely inside
		// smallFloat's range. Preserve the rational until type conversion.
		patch("func makeFloatFromLiteral(lit string) Value {", `func makeFloatFromLiteral(lit string) Value {
			if len(lit) >= 2 && len(lit) <= 19 {
				var numerator, denominator int64
				i:=0
				for ;i<len(lit);i++ {
					if lit[i]=='.' && denominator==0 {
						denominator=1
						continue
					}
					d:=lit[i]-'0'
					if d>9 {break}
					if i==18 && denominator==0 {break}
					numerator=10*numerator+int64(d)
					denominator*=10
				}
				if i==len(lit) && denominator!=0 {
					return ratVal{newRat().SetFrac64(numerator,denominator)}
				}
			}`)
	case "go/types/const":
		// Integer constants through 24/53 significant bits are already
		// exact. Keep the converted rational instead of rebuilding it
		// via a second trip through big.Rat and a rounded float.
		patch("case isFloat(typ):\n\t\tx := constant.ToFloat(x)", `case isFloat(typ):
		if rounded != nil && x.Kind() == constant.Int {
			if typ.kind == Float64 && constant.BitLen(x) <= 53 || typ.kind == Float32 && constant.BitLen(x) <= 24 {
				*rounded = constant.ToFloat(x)
				return true
			}
		}
		x := constant.ToFloat(x)`)
	case "go/types/builtins":
		// Keep shared argument checks and the len/cap defer on the caller.
		// The builtin switch is large. Separate its arms so a cold browser
		// need only compile the code for the builtins actually encountered.
		start := strings.Index(src, "\n\tswitch id {\n\tcase _Append:")
		end := strings.Index(src, "\n\tdefault:\n\t\tpanic(\"unreachable\")\n\t}\n\n\tassert(x.mode != invalid)")
		if start < 0 || end <= start {
			panic("unexpected builtin switch")
		}
		parts := strings.Split(src[start:end], "\n\tcase ")
		var calls, bodies strings.Builder
		calls.WriteString(parts[0])
		for _, arm := range parts[1:] {
			labels, body, ok := strings.Cut(arm, ":")
			if !ok {
				panic("unexpected builtin case")
			}
			label, _, _ := strings.Cut(labels, ",")
			name := "builtin" + strings.TrimPrefix(label, "_")
			fmt.Fprintf(&calls, "\n\tcase %s: return check.%s(x,call,id,args,nargs)\n", labels, name)
			fmt.Fprintf(&bodies, "\nfunc (check *Checker) %s(x *operand,call *ast.CallExpr,id builtinId,args []*operand,nargs int) (_ bool) {\n", name)
			if strings.Contains(body, "bin.") {
				bodies.WriteString("bin:=predeclaredFuncs[id]\n")
			}
			if strings.Contains(body, "argList") {
				bodies.WriteString("argList:=call.Args\n")
			}
			// Preserve breaks out of the original case.
			if strings.Contains(body, "break") {
				body = "switch { default: " + body + "\n}"
			}
			bodies.WriteString(body + "\n assert(x.mode!=invalid)\nreturn true\n}\n")
		}
		rest := strings.Index(src[end:], "\n// sliceElem")
		if rest < 0 {
			panic("unexpected builtin end")
		}
		src = src[:start] + calls.String() + "\n default: panic(\"unreachable\")\n }\n}\n" + bodies.String() + src[end+rest:]
	case "go/types/check":
		patch("type Checker struct {", "type Checker struct {\n promoted *methodProof\n selectors map[selectorKey]selectorHit")
		patch("func (check *Checker) initFiles(files []*ast.File) {", "func (check *Checker) initFiles(files []*ast.File) {\n check.promoted = nil\n check.selectors = nil")
	case "go/types/instantiate":
		patch("if !check.hasAllMethods(V, T, true, Identical, cause)", "if !check.implementsMethods(V, T, Ti, constraint, cause)")
	case "go/types/lookup":
		// Share the standard checker and its diagnostics with the reduced
		// method list. Only ordinary assignments supply a proof to populate.
		patch("if len(methods) == 0 {", `return check.missingMethodList(V, T, static, equivalent, cause, methods, nil)
    }
    func (check *Checker) missingMethodList(V, T Type, static bool, equivalent func(x, y Type) bool, cause *string, methods []*Func, proof *methodProof) (method *Func, wrongType bool) {
    if len(methods) == 0 {`)
		patch("obj, index, indirect := lookupFieldOrMethodImpl(V, false, m.pkg, m.name, false)", `obj, index, indirect := lookupFieldOrMethodImpl(V, false, m.pkg, m.name, false)
    if proof != nil {
       proof.record(m, obj, index, check.pkg)
    }`)
	case "go/types/assignments":
		// Delay formatting a call expression until we actually report an error.
		i, j := strings.Index(src, "func (check *Checker) assignment("), strings.Index(src, "func (check *Checker) initConst(")
		if i < 0 || j < i {
			panic("unexpected assignment checker")
		}
		src = src[:i] + strings.ReplaceAll(src[i:j], ", context)", ", check.assignmentContext(context, fun))") + src[j:]
		patch("func (check *Checker) assignment(x *operand, T Type, context string) {", `func (check *Checker) assignment(x *operand, T Type, context string) {
      check.assignOperand(x,T,context,nil)
    }
    func (check *Checker) assignmentContext(context string, fun ast.Expr) string {
      if fun != nil { return check.sprintf("argument to %s",fun) }
      return context
    }
    func (check *Checker) assignOperand(x *operand, T Type, context string, fun ast.Expr) {`)
		patch("x, T, context, cause)", "x, T, check.assignmentContext(context,fun), cause)")
		// A literal has no operands waiting for a final type. Its assignment
		// already checked representability and computed the rounded value.
		// Retain the full update on shifts, untyped results and type sets.
		patch("if val != nil {\n\t\t\tx.val = val", `if val != nil {
            if _,lit:=x.expr.(*ast.BasicLit); lit && x.mode==constant_ && newType!=x.typ && !isUntyped(newType) {
                if old,ok:=check.untyped[x.expr]; ok && !old.isLhs && old.mode==constant_ {
                    delete(check.untyped,x.expr)
                    x.typ,x.val=newType,val
                    check.recordTypeAndValue(x.expr,old.mode,newType,val)
                    goto typed
                }
            }
			x.val = val`)
		patch("// x.typ is typed", "typed: // x.typ is typed")

	case "go/types/call":
		patch("lookupFieldOrMethod(x.typ, x.mode == variable, check.pkg, sel, false)", "check.lookupSelector(x.typ,x.mode==variable,sel)")
		patch(`context := check.sprintf("argument to %s", call.Fun)`, "")
		patch("check.assignment(a, sigParams.vars[i].typ, context)", `check.assignOperand(a, sigParams.vars[i].typ, "", call.Fun)`)
		// Only partially instantiated arguments need a type-argument vector.
		patch("targsList = make([][]Type, n)", "")
		patch("targsList[i] = targs", "if targsList==nil {targsList=make([][]Type,n)}; targsList[i] = targs")
		// Variadic arguments share the final parameter type. The adjusted
		// tuple is local to inference and is never exposed as a signature.
		patch("vars := make([]*Var, npars-1)", "vars := make([]*Var, npars-1, nargs)")
		patch("for len(vars) < nargs {\n\t\t\t\t\tvars = append(vars, NewParam(last.pos, last.pkg, last.name, typ))", `if len(vars)<nargs {
    param:=NewParam(last.pos,last.pkg,last.name,typ)
    for len(vars)<nargs{vars=append(vars,param)}`)
		// Keep conversion and generic call state out of the common call frame.
		patch("// x.typ may be generic", `if ix==nil && x.mode!=invalid && x.mode!=typexpr && x.mode!=builtin {
      if sig,ok:=x.typ.(*Signature);ok && sig.TypeParams().Len()==0 {
        if len(call.Args)!=0 || sig.params.Len()!=0 || hasDots(call) {
          args, atargs:=check.genericExprList(call.Args)
          if !check.directArguments(call,sig,args,atargs) {
            sig=check.arguments(call,sig,nil,nil,args,atargs)
          }
        }
        return check.callResult(x,call,sig,x.mode==cgofunc)
      }
    }
    return check.otherCall(x,call,ix)
    }

    // A non-generic call with ordinary arguments needs no inference tuple.
    // Validate the complete shape before assigning any operand: fallback
    // must see pristine values, including multi-results and partial instances.
    func (check *Checker) directArguments(call *ast.CallExpr,sig *Signature,args []*operand,atargs [][]Type) bool {
        if atargs!=nil || hasDots(call) {return false}
        fixed:=sig.params.Len()
        if sig.variadic {
            fixed--
            if len(args)<fixed {return false}
        } else if len(args)!=fixed {return false}
        for _,a:=range args {
            if f,ok:=a.typ.(*Signature);ok && f.TypeParams().Len()!=0{return false}
        }
        for i,a:=range args {
            var target Type
            if i<fixed {target=sig.params.vars[i].typ} else {target=sig.params.vars[fixed].typ.(*Slice).elem}
            check.assignOperand(a,target,"",call.Fun)
        }
        return true
    }

    func (check *Checker) otherCall(x *operand, call *ast.CallExpr, ix *indexedExpr) exprKind {`)
		// Only instantiate and infer on the generic or named function path.
		patch("// ordinary function/method call", `return check.indirectCall(x,call,ix)
        }
        func (check *Checker) indirectCall(x *operand,call *ast.CallExpr,ix *indexedExpr) exprKind {`)
		patch("// determine result", `return check.callResult(x,call,sig,cgocall)
    }
    func (check *Checker) callResult(x *operand,call *ast.CallExpr,sig *Signature,cgocall bool) exprKind {`)
	case "go/types/named":
		// Importers add methods one at a time. Index large method lists at
		// mutation time so concurrent readers never need to populate a cache.
		patch("type Named struct {", "type Named struct {\n methodNames map[string]int")
		patch("t.methods = append(t.methods, m)", `t.methods = append(t.methods, m)
            if t.methodNames != nil {
                t.methodNames[m.name] = len(t.methods)-1
            } else if len(t.methods) >= 16 {
                t.methodNames = make(map[string]int, len(t.methods))
                for i, method := range t.methods {
                    t.methodNames[method.name] = i
                }
            }`)
		patch("func (t *Named) methodIndex(name string, foldCase bool) int {", `func (t *Named) methodIndex(name string, foldCase bool) int {
            if t.methodNames != nil && !foldCase && name != "_" {
                if i, ok := t.methodNames[name]; ok { return i }
                return -1
            }`)
	case "go/types/methodset":
		// The methodSet map is already keyed by Func.Id. Sort those keys
		// once instead of calling Object.Id twice per comparison in Wasm.
		start := strings.Index(src, "var list []*Selection")
		end := strings.Index(src, "return &MethodSet{list}")
		if start < 0 || end < start {
			panic("unexpected go/types method set")
		}
		src = src[:start] + `ids := make([]string, 0, len(base))
        for id, m := range base {
            if m != nil {
                ids = append(ids, id)
            }
        }
        sort.Strings(ids)
        list := make([]*Selection, len(ids))
        for i, id := range ids {
            m := base[id]
            m.recv = T
            list[i] = m
        }
        ` + src[end:]
	case "sort/slice":
		patch(`"internal/reflectlite"`, "")
		patch("(x any, less", "[S ~[]E,E any](x S, less")
		patch("rv := reflectlite.ValueOf(x)", "")
		patch("swap := reflectlite.Swapper(x)", "swap:=func(i,j int){x[i],x[j]=x[j],x[i]}")
		patch("rv.Len()", "len(x)")
	case "internal/bytealg/bytealg":
		cut("import (", "var MaxLen int")
		patch("func MakeNoZero(n int) []byte", "func MakeNoZero(n int) []byte {return make([]byte,n)}")
	case "unicode/letter":
		// For a sorted table, the first interval alone decides queries
		// through its high endpoint. Do not assume a particular stride.
		patch("func Is(rangeTab *RangeTable, r rune) bool {", `func Is(rangeTab *RangeTable, r rune) bool {
			if len(rangeTab.R16)>0 && uint32(r)<=uint32(rangeTab.R16[0].Hi) {
				x:=&rangeTab.R16[0]
				return uint16(r)>=x.Lo && (x.Stride==1 || (uint16(r)-x.Lo)%x.Stride==0)
			}`)
	case "unicode/utf16/utf16":
		// A full-length result can reuse its slice header. Invalid
		// non-BMP runes may still leave a shorter result.
		patch("return a[:n]", "if n==len(a) {return a}; return a[:n]")
	case "strings/strings":
		// Avoid building iterators for ASCII boundaries. Preserve the order and number of callback invocations, including a single rune.
		patch(`return TrimRightFunc(TrimLeftFunc(s, f), f)`, `if len(s)==0 { return s }
    if s[0]<utf8.RuneSelf {
    if f(rune(s[0])) {s=TrimLeftFunc(s[1:],f)}
} else {
    s=TrimLeftFunc(s,f)
}
if len(s)>0 && s[len(s)-1]<utf8.RuneSelf {
    if !f(rune(s[len(s)-1])) {return s}
    s=s[:len(s)-1]
}
return TrimRightFunc(s,f)`)
	case "internal/strconv/atoi":
		// Any decimal of at most 19 digits fits uint64. Other bases, widths and syntax errors use the normal parser.
		patch(`const fnParseUint = "ParseUint"`, `if base==10 && bitSize==64 && len(s)>0 && len(s)<=19 {
    var v uint64
    i:=0
    for ;i<len(s);i++ {
        d:=s[i]-'0'
        if d>9 {break}
        v=v*10+uint64(d)
    }
    if i==len(s){return v,nil}
}
const fnParseUint = "ParseUint"`)
	case "internal/strconv/atof":
		// Small unsigned decimals are exact in both float formats.
		// Leave signs, exponents, radix prefixes and errors to the parser.
		patch("f, n, err := parseFloatPrefix(s, bitSize)", `if len(s) > 0 && len(s) <= 7 {
			var v uint32
			i := 0
			for ; i < len(s); i++ {
				d := s[i]-'0'
				if d > 9 { break }
				v = v*10 + uint32(d)
			}
			if i == len(s) { return float64(v), nil }
		}
		f, n, err := parseFloatPrefix(s, bitSize)`)
	case "internal/strconv/deps":
		patch("import \"unsafe\"", "import \"math\"")
		for _, t := range []string{"32", "64"} {
			patch("*(*float"+t+")(unsafe.Pointer(&b))", "math.Float"+t+"frombits(b)")
			patch("*(*uint"+t+")(unsafe.Pointer(&f))", "math.Float"+t+"bits(f)")
		}
	case "maps/maps":
		patch("func clone(m any) any", "")
		patch("return clone(m).(M)", "out:=make(M,len(m));Copy(out,m);return out")
	case "strconv/number":
		// The portable reflect package uses strconv for tags. Keep number
		// diagnostics independent of errors.As to avoid an import cycle.
		patch(`"errors"`, "")
		patch("errors.New(", "numberError(")
	case "errors/wrap":
		patch(`"internal/reflectlite"`, `reflectlite "reflect"`)
		patch("var errorType = reflectlite.TypeOf((*error)(nil)).Elem()", "")
		patch("targetType.Implements(errorType)", "targetType.Implements(reflectlite.TypeOf((*error)(nil)).Elem())")
		patch("reflectlite.TypeOf(target).Comparable()", "comparableError(target)")
	case "strings/builder":
		patch("\"internal/abi\"", "")
		patch("(*Builder)(abi.NoEscape(unsafe.Pointer(b)))", "b")
	}
	return src
}

// Keep Go's software implementations and crypto.RegisterHash initializers.
// A standalone module has neither BoringCrypto nor a validated FIPS module.
func adaptHash(path, src string) string {
	switch path {
	case "crypto/ecdsa/ecdsa_legacy":
		// The generated source combines files with distinct rand imports.
		src = strings.ReplaceAll(src, `"math/rand/v2"`, `randv2 "math/rand/v2"`)
		return strings.ReplaceAll(src, "rand.NewChaCha8", "randv2.NewChaCha8")
	case "weak/pointer":
		// The collector and these ordinary Go entry points own weak identity
		// records; no native-runtime linkname is needed.
		src = src[:strings.Index(src, "// Implemented in runtime.")]
		return strings.NewReplacer(
			"runtime_registerWeakPointer(", "runtime.RegisterWeakPointer(",
			"runtime_makeStrongFromWeak(", "runtime.MakeStrongFromWeak(",
		).Replace(src)
	case "crypto/tls/cache":
		// Parsing without the optional weak certificate cache preserves the
		// result and prevents extending certificate lifetimes.
		return `package tls
		import "crypto/x509"
		type weakCertCache struct{}
		func (*weakCertCache) newCert(der []byte) (*x509.Certificate,error) { return x509.ParseCertificate(der) }
		var globalCertCache = new(weakCertCache)
		`
	case "crypto/tls/cipher_suites":
		// This target selects portable Go crypto rather than native CPU
		// assembly; preserve the upstream software cipher preference.
		src = strings.ReplaceAll(src, `"internal/cpu"`, "")
		for _, flag := range []string{"X86.HasAES", "X86.HasPCLMULQDQ", "X86.HasSSE41", "X86.HasSSSE3", "ARM64.HasAES", "ARM64.HasPMULL", "S390X.HasAESCTR", "S390X.HasAES", "S390X.HasGHASH"} {
			src = strings.ReplaceAll(src, "cpu."+flag, "false")
		}
		return src
	case "crypto/rand/rand":
		// Use the same host entropy source as the default Reader. Keep the
		// original ReadFull behavior for callers that replace Reader.
		src = strings.ReplaceAll(src, `"crypto/internal/boring"`, `"runtime"`)
		src = strings.ReplaceAll(src, "func fatal(string)", "func fatal(msg string) { println(msg); runtime.Breakpoint() }")
		return src[:strings.Index(src, "if boring.Enabled {")] + "drbg.Read(b)" + src[strings.Index(src, "\n\t} else {"):]
	case "crypto/internal/rand/rand":
		// Host randomness replaces the platform DRBG and BoringCrypto.
		// The default reader and the GODEBUG custom-reader policy remain.
		src = strings.ReplaceAll(src, `"crypto/internal/boring"`, "")
		src = src[:strings.Index(src, "type reader struct")] + `type reader struct{ drbg.DefaultReader }
			func (reader) Read(b []byte) (int,error) { drbg.Read(b); return len(b),nil }
		` + src[strings.Index(src, "var Reader io.Reader"):]
		return strings.ReplaceAll(src, "fips140SetTestingReader(r)", "drbg.SetTestingReader(r)")
	case "testing/cryptotest/rand":
		// Use ordinary package calls for the native runtime linkname hooks.
		src = strings.Replace(src, `cryptorand "crypto/rand"`, "internalrand \"crypto/internal/rand\"\ncryptorand \"crypto/rand\"", 1)
		src = strings.Replace(src, "func randSetTestingReader(r io.Reader)", "func randSetTestingReader(r io.Reader) { internalrand.SetTestingReader(r) }", 1)
		return strings.Replace(src, "func testingCheckParallel(t *testing.T)", "func testingCheckParallel(t *testing.T) { testing.CheckParallel(t) }", 1)
	case "testing/synctest/synctest":
		src = strings.Replace(src, "ok = testingSynctestTest(t, f)", "testingSynctestTest(t, f, &ok)", 1)
		return strings.Replace(src, "func testingSynctestTest(t *testing.T, f func(*testing.T)) bool", "func testingSynctestTest(t *testing.T, f func(*testing.T), result *bool) { testing.SynctestTest(t,f,result) }", 1)
	case "crypto/internal/constanttime/constant_time":
		// Go lowers this helper as an intrinsic. Wasm also represents
		// boolean comparison results as integer zero or one.
		return src[:strings.Index(src, "func boolToUint8(")] + "func boolToUint8(b bool) uint8\n"
	case "crypto/subtle/dit":
		// The Go wasm target takes the path without ARM64 DIT support.
		return src[:strings.Index(src, "import (")] + "func WithDataIndependentTiming(f func()) { f() }\n"
	case "crypto/internal/fips140only/fips140only":
		// Host randomness does not provide a validated DRBG.
		return strings.NewReplacer(
			`"crypto/fips140"`, `"crypto/internal/fips140"`,
		).Replace(src)
	case "crypto/internal/boring/notboring":
		// Linker code-signature markers do not have a runtime effect.
		src = strings.ReplaceAll(src, `"crypto/internal/boring/sig"`, "")
		return strings.ReplaceAll(src, "sig.StandardCrypto()", "")
	case "crypto/internal/fips140/nistec/p256":
		// Linear WebAssembly memory is little-endian.
		src = strings.ReplaceAll(src, `"crypto/internal/fips140deps/cpu"`, "")
		src = strings.ReplaceAll(src, "cpu.BigEndian", "false")
	case "crypto/internal/fips140hash/hash":
		// The Go linker normally unwraps SHA3 through go:linkname.
		// In Go 1.26 its sole field is the embedded digest at offset zero.
		src = strings.ReplaceAll(src, `_ "unsafe"`, `"unsafe"`)
		return strings.ReplaceAll(src, "func sha3Unwrap(*sha3.SHA3) *fsha3.Digest", `
			var _ [unsafe.Sizeof(sha3.SHA3{})]byte = [unsafe.Sizeof(fsha3.Digest{})]byte{}
			func sha3Unwrap(s *sha3.SHA3) *fsha3.Digest { return (*fsha3.Digest)(unsafe.Pointer(s)) }`)
	case "crypto/internal/fips140/sha3/keccakf":
		// WebAssembly linear memory is little-endian.
		src = strings.ReplaceAll(src, `"crypto/internal/fips140deps/cpu"`, "")
		src = strings.ReplaceAll(src, "cpu.BigEndian", "false")
	case "crypto/internal/fips140/aes/gcm/gcm_nonces":
		// Random GCM nonces come from the same mandatory host entropy
		// source as the default Reader, independent of crypto/rand.Reader
		// overrides. The shared drbg path also honors cryptotest's explicit
		// test-only override of all implicit crypto randomness.
		src = strings.ReplaceAll(src, "fips140.Enabled", "fips140.Enforced()")
	case "crypto/aes/aes", "crypto/hmac/hmac", "crypto/sha1/sha1", "crypto/sha256/sha256", "crypto/sha512/sha512":
		src = strings.ReplaceAll(src, `"crypto/internal/boring"`, "")
		src = strings.ReplaceAll(src, "\n\tboring.Unreachable()", "")
		for {
			before, branch, ok := strings.Cut(src, "\n\tif boring.Enabled {")
			if !ok {
				return src
			}
			_, after, ok := strings.Cut(branch, "\n\t}")
			if !ok {
				panic(path + ": unexpected BoringCrypto dispatch")
			}
			src = before + after
		}
	}
	if strings.HasPrefix(path, "crypto/internal/fips140/") {
		return strings.NewReplacer(
			`"crypto/internal/fips140deps/byteorder"`, `"internal/byteorder"`,
			"fips140.RecordApproved()", "fips140.RequirePortable()",
			"fips140.RecordNonApproved()", "fips140.RequirePortable()",
		).Replace(src)
	}
	return src
}

func generate(pkg, files string) {
	imports := map[string]bool{}
	copyrights := map[string]bool{}
	var decls bytes.Buffer
	var packageName string
	for _, file := range strings.Fields(files) {
		path := pkg + "/" + file
		sourcePath := path
		if strings.HasPrefix(pkg, "golang.org/x/crypto/") {
			sourcePath = "vendor/" + path
		}
		if pkg == "net/http/internal/httpguts" {
			sourcePath = "vendor/golang.org/x/net/http/httpguts/" + file
			if file == "punycode" {
				sourcePath = "net/http/cookiejar/punycode"
			}
		}
		raw, err := os.ReadFile(filepath.Join(runtime.GOROOT(), "src", sourcePath+".go"))
		must(err)
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "// Copyright ") {
				copyrights[line] = true
			}
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path+".go", adapt(path, string(raw)), parser.SkipObjectResolution)
		must(err)
		if packageName == "" {
			// Versioned import paths such as math/rand/v2 still declare package rand.
			packageName = f.Name.Name
		}
		for _, imp := range f.Imports {
			spec := imp.Path.Value
			if imp.Name != nil {
				if imp.Name.Name == "_" {
					continue
				}
				spec = imp.Name.Name + " " + spec
			}
			imports[spec] = true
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
	fmt.Fprintln(&out, "package", packageName)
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

func adaptRandV2(path string, patch, cut func(string, string)) {
	switch path {
	case "internal/chacha8rand/chacha8":
		// Select Go's portable implementation in place of architecture-specific assembly.
		patch(`"internal/cpu"`, "")
		patch(`"unsafe"`, "")
		cut("// Offsets into internal/cpu", "const (\n\tctrInc")
		patch("func block(seed *[4]uint64, blocks *[32]uint64, counter uint32)",
			"func block(seed *[4]uint64, blocks *[32]uint64, counter uint32) { block_generic(seed,blocks,counter) }")
	case "internal/chacha8rand/chacha8_generic":
		patch(`"internal/goarch"`, "")
		patch("goarch.BigEndian", "false") // Wasm loads always use little endian.
	case "math/rand/v2/rand":
		// No per-thread runtime.rand exists in a Wasm instance. The default
		// source runs synchronously on the cooperative scheduler. Seed it on
		// first use, after the host has had a chance to set the module clock.
		patch(`_ "unsafe" // for go:linkname`, `"time"`)
		patch("func runtime_rand() uint64", `var defaultSource *PCG
		func runtime_rand() uint64 {
			if defaultSource == nil {
				seed := uint64(time.Now().UnixNano())
				defaultSource = NewPCG(seed, ^seed)
			}
			return defaultSource.Uint64()
		}`)
	}
}

// js/wasm has no process signal source. Preserve Go's channel registry,
// cancellation and NotifyContext without a runtime signal receiver.
func adaptSignals(path string, patch, cut func(string, string)) {
	switch path {
	case "os/signal/signal":
		patch(`"slices"`, "")
		cut("ref [numSig]int64", "type handler struct")
		patch("type handler struct", "}\ntype handler struct")
		patch(", action func(int)", "")
		patch("action(n)", "")
		patch("handlers.ref[n]--", "")
		patch("cancel(sig, ignoreSignal)", "cancel(sig)")
		patch("cancel(sig, disableSignal)", "cancel(sig)")
		cut("var (", "func Notify(")
		cut("if handlers.ref[n] == 0", "handlers.ref[n]++")
		patch("handlers.ref[n]++", "")
		cut("func Stop(c chan<- os.Signal)", "func NotifyContext(")
		patch("func NotifyContext(", `func Stop(c chan<- os.Signal) {
			handlers.Lock()
			delete(handlers.m, c)
			handlers.Unlock()
		}
		func NotifyContext(`)
	case "os/signal/signal_unix":
		cut("func signal_disable(", "const (")
	}
}
