module example.org/script

go 1.26.0

require example.org/stage v0.0.0

replace example.org/stage => ../host

require github.com/go-wyvern/go2wasm v0.0.0 // indirect

replace github.com/go-wyvern/go2wasm => ../../..
