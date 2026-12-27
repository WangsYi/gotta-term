//go:build windows

package voice

import (
	"testing"
	"unsafe"
)

func TestWinGATTDescriptorValueStructLayout(t *testing.T) {
	// Windows bthledef.h BTH_LE_GATT_DESCRIPTOR_VALUE requires an 80-byte struct
	// with DataSize at offset 72 (48-byte union sized by CharacteristicFormat).
	var v bthLEGattDescriptorValue
	if got := unsafe.Sizeof(v); got != 80 {
		t.Fatalf("sizeof(bthLEGattDescriptorValue) = %d, want 80", got)
	}
	if got := unsafe.Offsetof(v.dataSize); got != 72 {
		t.Fatalf("offsetof(bthLEGattDescriptorValue.dataSize) = %d, want 72", got)
	}
}
