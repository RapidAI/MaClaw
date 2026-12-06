//go:build !windows && !linux && !darwin

package toolresult

import (
	"errors"
	"os"
)

// publishExclusive reports that this platform cannot publish a finished temp
// without either replacing an existing name or creating the final name before
// the bytes are complete. The caller leaves the destination absent.
func publishExclusive(string, string) error {
	return errors.New("toolresult: atomic exclusive publish is unavailable")
}

func exclusiveCollision(err error) bool {
	return os.IsExist(err)
}
