//go:build windows

package rdpd

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// IsParsecVDDInstalled reports whether the Parsec Virtual Display Adapter
// (HardwareID: Root\Parsec\VDA under ROOT\DISPLAY\*) is installed on this host.
func IsParsecVDDInstalled() bool {
	if root, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\ROOT\DISPLAY`, registry.ENUMERATE_SUB_KEYS); err == nil {
		names, rErr := root.ReadSubKeyNames(-1)
		_ = root.Close()
		if rErr == nil {
			for _, name := range names {
				sub, sErr := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Enum\ROOT\DISPLAY\`+name, registry.QUERY_VALUE)
				if sErr != nil {
					continue
				}
				hwIDs, _, vErr := sub.GetStringsValue("HardwareID")
				_ = sub.Close()
				if vErr == nil {
					for _, id := range hwIDs {
						if strings.EqualFold(strings.TrimSpace(id), `Root\Parsec\VDA`) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}
