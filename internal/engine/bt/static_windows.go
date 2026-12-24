//go:build windows && cgo

package bt

// Under cgo the torrent client pulls in the MinGW C++ runtime via libutp.
// Link it into the host: the isolated plugin worker re-execs this binary
// without PATH and must not depend on DLLs from the developer's toolchain.

// #cgo LDFLAGS: -static
import "C"
