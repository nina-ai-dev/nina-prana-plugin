//go:build !wasip1

// nina-prana-module is a WASM module only (main.go): GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared ./cmd/nina-prana-module.
package main

func main() {
	println("nina-prana-module is a WASM module for Nina: GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared")
}
