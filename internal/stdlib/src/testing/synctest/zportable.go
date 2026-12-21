//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package synctest

import "internal/synctest"
import "testing"

// synctest.go
func Test(t *testing.T, f func(*testing.T)) {
	var ok bool
	synctest.Run(func() {
		testingSynctestTest(t, f, &ok)
	})
	if !ok {

		t.FailNow()
	}
}
func testingSynctestTest(t *testing.T, f func(*testing.T), result *bool) {
	testing.SynctestTest(t, f, result)
}
func Wait() {
	synctest.Wait()
}
