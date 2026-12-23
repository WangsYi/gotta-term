//go:build !windows

package voice

import "fmt"

func TriggerSystemDictation() error {
	return fmt.Errorf("system voice typing shortcut (Win+H) is only available on Windows")
}
