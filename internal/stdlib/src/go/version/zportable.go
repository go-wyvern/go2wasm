//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2023 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package version

import "internal/gover"
import "strings"

// version.go
func stripGo(v string) string {
	v, _, _ = strings.Cut(v, "-")
	if len(v) < 2 || v[:2] != "go" {
		return ""
	}
	return v[2:]
}
func Lang(x string) string {
	v := gover.Lang(stripGo(x))
	if v == "" {
		return ""
	}
	if strings.HasPrefix(x[2:], v) {
		return x[:2+len(v)]
	} else {
		return "go" + v
	}
}
func Compare(x, y string) int {
	return gover.Compare(stripGo(x), stripGo(y))
}
func IsValid(x string) bool {
	return gover.IsValid(stripGo(x))
}
