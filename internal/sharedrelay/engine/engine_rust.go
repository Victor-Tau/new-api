//go:build relay_rust && cgo

// Package engine binds the shared Relay to its in-process execution engine.
package engine

/*
#cgo LDFLAGS: ${SRCDIR}/target/release/librelay_host.a -ldl -lpthread -lm
#include <stdint.h>
#include <stdbool.h>
#include <stdlib.h>
typedef struct Gateway Gateway;
typedef struct { void *data; size_t size; int32_t status; } Reply;
Reply relay_execution(const Gateway *, const char *, const void *, size_t, int64_t, bool);
Reply relay_prefix(const void *, size_t, size_t);
Gateway *relay_open(void);
void relay_close(Gateway *);
uint64_t relay_wait(Gateway *);
size_t relay_dispatch(const void *, size_t, const void *, size_t, uint64_t);
int32_t relay_apply(Gateway *, const char *, void *, size_t, size_t, int64_t, int64_t);
int32_t relay_persist(const char *, const void *, size_t, bool);
const char *relay_allocator(void);
void *relay_buffer(size_t);
void relay_free(void *, size_t);
*/
import "C"

import (
	"runtime"
	"syscall"
	"unsafe"
)

type Gateway struct{ native *C.Gateway }

func New() *Gateway {
	g := &Gateway{native: C.relay_open()}
	runtime.AddCleanup(g, func(ptr *C.Gateway) { C.relay_close(ptr) }, g.native)
	return g
}

func (g *Gateway) WaitNS() uint64 {
	n := C.relay_wait(g.native)
	runtime.KeepAlive(g)
	return uint64(n)
}

func (g *Gateway) Apply(op string, raw []byte, now, deadline int64) ([]byte, int) {
	// Identifiers, model and protocol together fit within the 8 KiB
	// control-plane limit. Output may include fields absent in the claim.
	if cap(raw) < 8<<10 {
		b := make([]byte, len(raw), max(8<<10, len(raw)))
		copy(b, raw)
		raw = b
	}
	operation := C.CString(op)
	defer C.free(unsafe.Pointer(operation))
	n := C.relay_apply(g.native, operation, unsafe.Pointer(unsafe.SliceData(raw)), C.size_t(len(raw)), C.size_t(cap(raw)), C.int64_t(now), C.int64_t(deadline))
	runtime.KeepAlive(g)
	if n <= 0 {
		return nil, -int(n)
	}
	return raw[:n], 200
}

func Persist(path string, data []byte, first bool) error {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	status := C.relay_persist(name, unsafe.Pointer(unsafe.SliceData(data)), C.size_t(len(data)), C.bool(first))
	if status != 0 {
		return syscall.Errno(status)
	}
	return nil
}

func Buffer(n int) ([]byte, func()) {
	p := C.relay_buffer(C.size_t(n))
	if p == nil {
		return nil, nil
	}
	return unsafe.Slice((*byte)(p), n), func() { C.relay_free(p, C.size_t(n)) }
}

func Version() string {
	s := C.GoString(C.relay_allocator())
	if s == "system" || s == "" {
		return "rust/" + s
	}
	return "rust/jemalloc-" + s
}

func Dispatch(protocol string, wire []byte, limit int64) int {
	return int(C.relay_dispatch(unsafe.Pointer(unsafe.StringData(protocol)), C.size_t(len(protocol)), unsafe.Pointer(unsafe.SliceData(wire)), C.size_t(len(wire)), C.uint64_t(limit)))
}

func takeReply(reply C.Reply) ([]byte, int) {
	if reply.data == nil {
		return nil, int(reply.status)
	}
	defer C.relay_free(reply.data, reply.size)
	return C.GoBytes(reply.data, C.int(reply.size)), int(reply.status)
}

func (g *Gateway) Execution(path string, descriptor []byte, now int64, finish bool) ([]byte, int) {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	result := C.relay_execution(g.native, name, unsafe.Pointer(unsafe.SliceData(descriptor)), C.size_t(len(descriptor)), C.int64_t(now), C.bool(finish))
	runtime.KeepAlive(g)
	return takeReply(result)
}

func Prefix(metadata []byte, size int) ([]byte, int) {
	return takeReply(C.relay_prefix(unsafe.Pointer(unsafe.SliceData(metadata)), C.size_t(len(metadata)), C.size_t(size)))
}
