//go:build arm64

#include "textflag.h"

// cpuPause is the spin-wait hint used by the pool's polling loops.
TEXT ·cpuPause(SB), NOSPLIT, $0-0
	YIELD
	RET
