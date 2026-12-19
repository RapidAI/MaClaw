//go:build amd64

#include "textflag.h"

// cpuPause is the spin-wait hint used by the pool's polling loops. PAUSE
// de-pipelines the core and yields issue slots to an SMT sibling.
TEXT ·cpuPause(SB), NOSPLIT, $0-0
	PAUSE
	RET
