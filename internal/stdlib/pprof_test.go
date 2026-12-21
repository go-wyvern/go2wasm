package stdlib_test

import (
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestHTTPPprofRoutes(t *testing.T) {
	const source = `package main
import (
    "fmt"
    "net/http"
    "net/http/httptest"
    _ "net/http/pprof"
    "strings"
)
func main() {
    for _, tc := range []struct { path string; code int; body string }{
        {"/debug/pprof/", 200, "goroutine"},
        {"/debug/pprof/goroutine?debug=1", 200, "goroutine profile: total"},
        {"/debug/pprof/goroutine", 500, "unsupported operation"},
        {"/debug/pprof/missing", 404, "Unknown profile"},
        {"/debug/pprof/profile?seconds=1", 500, "unsupported operation"},
        {"/debug/pprof/symbol", 200, "num_symbols: 1"},
    } {
        w := httptest.NewRecorder()
        r := httptest.NewRequest("GET", tc.path, nil)
        http.DefaultServeMux.ServeHTTP(w, r)
        if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
            panic(fmt.Sprintf("%s: %d %q", tc.path, w.Code, w.Body.String()))
        }
    }
}
`
	e := go2wasm.New()
	module, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(module); err != nil {
		t.Fatal(err)
	}
}
