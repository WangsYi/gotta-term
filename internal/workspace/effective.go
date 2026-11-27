package workspace

import (
	"gotta/internal/keymap"
	"gotta/internal/settings"
)

// EffectiveChord returns a binding's live chord: the user's override in
// settings, else the default; "" means unbound.
func (w *Workspace) EffectiveChord(action string) string {
	v := settings.Current().Values()
	if c, ok := v.KeyOverrides[action]; ok {
		return c
	}
	for _, b := range keymap.Defaults {
		if b.Action == action {
			return b.Win
		}
	}
	return ""
}
