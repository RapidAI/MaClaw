//go:build !amd64

package tensor

func q8pFFNAvailable() bool { return false }

func q8pFFNTile(dst1, dst2 *Q8Act, act, act2 *Q8Act, wg, wu *Q8Packed, m0, p, rows int) {}
