package engine

import (
	"context"
	"errors"

	"github.com/tetratelabs/wazero"
)

// Browser builds use the JavaScript bridge in the Web SDK's execution Worker.
func InstallJS(ctx context.Context, rt wazero.Runtime) (func(context.Context) func(), error) {
	return nil, errors.New("syscall/js: use the browser SDK to run modules that require JavaScript")
}
