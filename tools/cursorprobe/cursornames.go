// cursornames.go — map a cursor handle back to the system cursor it is.
package main

import (
	"fmt"
	"unsafe"
)

var procLoadCursor = user32.NewProc("LoadCursorW")

const (
	idcArrow   = 32512
	idcIBeam   = 32513
	idcWait    = 32514
	idcCross   = 32515
	idcUp      = 32516
	idcSizeNW  = 32642
	idcSizeNE  = 32643
	idcSizeSW  = 32644
	idcSizeSE  = 32645
	idcSizeNS  = 32646
	idcSizeWE  = 32647
	idcSizeAll = 32648
	idcNo      = 32649
	idcHand    = 32650
	idcAppStart = 32650
	idcHelp   = 32651
)

// systemCursors are the stock shapes a CSS cursor keyword maps to.
var systemCursors = []struct {
	name string
	id   uint16
}{
	{"IDC_ARROW", idcArrow},
	{"IDC_IBEAM", idcIBeam},
	{"IDC_WAIT", idcWait},
	{"IDC_CROSS", idcCross},
	{"IDC_UP", idcUp},
	{"IDC_SIZENW", idcSizeNW},
	{"IDC_SIZENE", idcSizeNE},
	{"IDC_SIZESW", idcSizeSW},
	{"IDC_SIZESE", idcSizeSE},
	{"IDC_SIZENS", idcSizeNS},
	{"IDC_SIZEWE", idcSizeWE},
	{"IDC_SIZEALL", idcSizeAll},
	{"IDC_NONE", idcNo},
	{"IDC_HAND", idcHand},
	{"IDC_HELP", idcHelp},
}

// describeCursor resolves a cursor handle to a stock system cursor name, or
// reports that it is a cursor the process created itself (a custom CSS
// cursor image, or a copy of a stock one).
func describeCursor(hcur uintptr) string {
	for _, sc := range systemCursors {
		r, _, _ := procLoadCursor.Call(0, uintptr(unsafe.Pointer(uint16Ptr(sc.id))))
		if r != 0 && r == hcur {
			return sc.name
		}
	}
	return "custom/process-local"
}

func uint16Ptr(v uint16) *uint16 { return &v }

func init() {
	// Keep the identifier list honest at compile time.
	_ = idcAppStart
	fmt.Sprint()
}
