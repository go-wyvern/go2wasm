package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"runtime"

	"github.com/go-wyvern/go2wasm/internal/wasm"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// MountGOROOT grants one instance read-only access to a selected Go tree.
// The guest uses slash-separated paths relative to the root. No host file
// descriptors, absolute paths or host error strings cross this boundary.
func MountGOROOT(ctx context.Context, rt wazero.Runtime, path string) (io.Closer, error) {
	// A browser has no local Go installation. os.Root on js cannot
	// guarantee confinement when the host filesystem changes.
	if runtime.GOOS == "js" {
		return nil, errors.ErrUnsupported
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	tree := root.FS()
	read := func(ctx context.Context, m api.Module, op, addr, length, dst, capacity uint32) int32 {
		mem := m.ExportedMemory("memory")
		if mem == nil || length > 64<<10 || int32(capacity) < 0 {
			return -1
		}
		src, ok := mem.Read(addr, length)
		if !ok {
			return -1
		}
		out, ok := mem.Read(dst, capacity)
		if !ok || ctx.Err() != nil {
			return -1
		}
		n, err := readGOROOT(tree, op, string(src), out)
		switch {
		case err == nil:
			return int32(n)
		case errors.Is(err, fs.ErrNotExist):
			return -2
		case errors.Is(err, fs.ErrInvalid):
			return -1
		default:
			return -3
		}
	}
	_, err = rt.NewHostModuleBuilder(wasm.FSModule).NewFunctionBuilder().WithFunc(read).Export("read").Instantiate(ctx)
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// The operation is a nonnegative file offset or a metadata request.
// See the guest side of this ABI in internal/stdlib/src/os/goroot.go.
func readGOROOT(tree fs.FS, op uint32, name string, out []byte) (int, error) {
	if !fs.ValidPath(name) {
		return 0, fs.ErrInvalid
	}
	if op == ^uint32(1) {
		fi, err := fs.Lstat(tree, name)
		if err != nil {
			return 0, err
		}
		return writeFileInfo(out, fi)
	}
	fi, err := fs.Stat(tree, name)
	if err != nil {
		return 0, err
	}
	switch op {
	case ^uint32(0):
		return writeFileInfo(out, fi)
	case ^uint32(2):
		if !fi.IsDir() {
			return 0, fs.ErrInvalid
		}
		entries, err := fs.ReadDir(tree, name)
		if err != nil {
			return 0, err
		}
		// Sorted names and types suffice for WalkDir. The guest asks for
		// full metadata only if the caller requests DirEntry.Info.
		n := 0
		for _, d := range entries {
			size := 8 + len(d.Name())
			if size > (16<<20)-n {
				return 0, fs.ErrInvalid
			}
			if n+size <= len(out) {
				binary.LittleEndian.PutUint32(out[n:], uint32(len(d.Name())))
				binary.LittleEndian.PutUint32(out[n+4:], uint32(d.Type()))
				copy(out[n+8:], d.Name())
			}
			n += size
		}
		return n, nil
	}
	if int32(op) < 0 || !fi.Mode().IsRegular() {
		return 0, fs.ErrInvalid
	}
	f, err := tree.Open(name)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	reader, ok := f.(io.ReaderAt)
	if !ok {
		return 0, fs.ErrInvalid
	}
	n, err := reader.ReadAt(out, int64(op))
	if err == io.EOF {
		err = nil
	}
	return n, err
}

func writeFileInfo(out []byte, fi fs.FileInfo) (int, error) {
	if len(out) < 24 {
		return 0, fs.ErrInvalid
	}
	binary.LittleEndian.PutUint32(out, uint32(fi.Mode()))
	binary.LittleEndian.PutUint32(out[4:], uint32(fi.ModTime().Nanosecond()))
	binary.LittleEndian.PutUint64(out[8:], uint64(fi.ModTime().Unix()))
	binary.LittleEndian.PutUint64(out[16:], uint64(fi.Size()))
	return 24, nil
}
