//go:build !js || !wasm

package compiler

import "github.com/go-wyvern/go2wasm/internal/linker"

func runningHost([]byte, bool) (linker.Contract, func(string) ([]byte, error), error) {
	return linker.Contract{}, nil, nil
}

func (e *Engine) prepareRunning([]byte) (func(map[string][]byte) ([]byte, error), error) {
	return nil, nil
}
