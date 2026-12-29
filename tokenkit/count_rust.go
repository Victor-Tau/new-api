//go:build tokenkit_rust && cgo

package tokenkit

/*
#cgo LDFLAGS: ${SRCDIR}/rust/target/release/libtokenkit.a -ldl -lpthread -lm
#cgo noescape tokenkit_count
#cgo nocallback tokenkit_count
#cgo noescape tokenkit_estimate
#cgo nocallback tokenkit_estimate
#include <stdbool.h>
#include <stddef.h>
size_t tokenkit_count(const void *data, size_t len, bool cl100k, size_t limit);
double tokenkit_estimate(const void *data, size_t len, const double *weights, size_t size);
*/
import "C"

import (
	"runtime"
	"unsafe"
)

// A cgo call releases its Go scheduler slot. Limit simultaneous native calls
// so a burst of long prompts cannot create a thread per request.
var nativeSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

func countRust(text string, cl100k bool) int {
	nativeSlots <- struct{}{}
	// Rust borrows the string for one synchronous call, including embedded NULs.
	n := C.tokenkit_count(unsafe.Pointer(unsafe.StringData(text)), C.size_t(len(text)), C.bool(cl100k), maxRunBytes)
	<-nativeSlots
	if n > C.size_t(len(text)) {
		return 0
	}
	return int(n)
}

// Note: .agents/notes/implemented/architecture/2026-12-25-tokenkit-native-counting.md
func countOpenAI(text string, cl100k bool) int {
	if n := countRust(text, cl100k); n > 0 {
		return n
	}
	return countGo(text, cl100k)
}

func estimateRust(text string, w *weights) float64 {
	nativeSlots <- struct{}{}
	n := C.tokenkit_estimate(unsafe.Pointer(unsafe.StringData(text)), C.size_t(len(text)),
		(*C.double)(unsafe.Pointer(&w[0])), C.size_t(len(w)))
	<-nativeSlots
	return float64(n)
}

func estimateText(text string, w *weights) float64 {
	// Small fragments such as streaming deltas cost less than a cgo call.
	if len(text) >= 32 {
		if n := estimateRust(text, w); n >= 0 {
			return n
		}
	}
	return estimateGo(text, w)
}
