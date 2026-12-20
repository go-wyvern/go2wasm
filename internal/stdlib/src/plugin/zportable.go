//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2016 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package plugin

import "errors"

// plugin.go
type Plugin struct {
	pluginpath string
	err        string
	loaded     chan struct{}
	syms       map[string]any
}

func Open(path string) (*Plugin, error) {
	return open(path)
}
func (p *Plugin) Lookup(symName string) (Symbol, error) {
	return lookup(p, symName)
}

type Symbol any

// plugin_stubs.go
func lookup(p *Plugin, symName string) (Symbol, error) {
	return nil, errors.New("plugin: not implemented")
}
func open(name string) (*Plugin, error) {
	return nil, errors.New("plugin: not implemented")
}
