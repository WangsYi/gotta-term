//go:build windows

package voice

import (
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var (
	procRtlMoveMemory    = kernel32DLL.NewProc("RtlMoveMemory")
	procGattGetServices  = bthPropsDLL.NewProc("BluetoothGATTGetServices")
	procGattGetChars     = bthPropsDLL.NewProc("BluetoothGATTGetCharacteristics")
	procGattGetDescs     = bthPropsDLL.NewProc("BluetoothGATTGetDescriptors")
	procGattSetDescVal   = bthPropsDLL.NewProc("BluetoothGATTSetDescriptorValue")
	procGattSetCharVal   = bthPropsDLL.NewProc("BluetoothGATTSetCharacteristicValue")
	procGattRegisterEvt  = bthPropsDLL.NewProc("BluetoothGATTRegisterEvent")
	procGattUnregEvt     = bthPropsDLL.NewProc("BluetoothGATTUnregisterEvent")
	gattCallbackInitOnce sync.Once
	gattCallbackCtl      uintptr
	gattCallbackAud      uintptr
	gattRegistry         sync.Map // uintptr -> *RC003Listener
	gattNextToken        atomic.Uintptr
)

const (
	gattFlagWriteWithoutResponse = 0x00000002
	gattDescTypeCCCD             = 2
	gattEvtValueChanged          = 0
	gattCCCDUUID                 = 0x2902
)

// BTH_LE_UUID (20 bytes on amd64: 1-byte IsShortUuid + 3-byte pad + 16-byte union).
type bthLEGattUUID struct {
	isShortUUID byte
	_           [3]byte
	longUUID    winGUID
}

func (u bthLEGattUUID) isShort(v uint16) bool {
	return u.isShortUUID != 0 && uint16(u.longUUID.Data1) == v
}

func (u bthLEGattUUID) String() string {
	if u.isShortUUID != 0 {
		return fmt.Sprintf("0x%04X", uint16(u.longUUID.Data1))
	}
	g := u.longUUID
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1, g.Data2, g.Data3, g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

type bthLEGattService struct {
	serviceUUID     bthLEGattUUID
	attributeHandle uint16
	_               uint16
}

type bthLEGattCharacteristic struct {
	serviceHandle             uint16
	_                         uint16
	characteristicUUID        bthLEGattUUID
	attributeHandle           uint16
	characteristicValueHandle uint16
	isBroadcastable           byte
	isReadable                byte
	isWritable                byte
	isWritableWithoutResponse byte
	isSignedWritable          byte
	isNotifiable              byte
	isIndicatable             byte
	hasExtendedProperties     byte
}

type bthLEGattDescriptor struct {
	serviceHandle        uint16
	characteristicHandle uint16
	descriptorType       int32
	descriptorUUID       bthLEGattUUID
	attributeHandle      uint16
	_                    uint16
}

// BTH_LE_GATT_DESCRIPTOR_VALUE (80 bytes on Windows x64/x86):
// DescriptorType(4) + DescriptorUuid(20) + 48-byte union (largest member is
// CharacteristicFormat containing two 20-byte BTH_LE_UUIDs) + DataSize(4) + Data(4).
type bthLEGattDescriptorValue struct {
	descriptorType int32
	descriptorUUID bthLEGattUUID
	isNotify       byte
	isIndicate     byte
	_              [46]byte
	dataSize       uint32
	data           [4]byte
}

type bthLEGattValueChangedEventReg struct {
	numCharacteristics uint16
	_                  [2]byte
	characteristics    [1]bthLEGattCharacteristic
}

func initGATTCallbacks() {
	gattCallbackInitOnce.Do(func() {
		gattCallbackCtl = syscall.NewCallback(func(_ int32, evPtr, ctx uintptr) uintptr {
			if l, ok := gattRegistry.Load(ctx); ok {
				if data := extractGATTEventBytes(evPtr); len(data) > 0 {
					l.(*RC003Listener).sess.HandleControl(data)
				}
			}
			return 0
		})
		gattCallbackAud = syscall.NewCallback(func(_ int32, evPtr, ctx uintptr) uintptr {
			if l, ok := gattRegistry.Load(ctx); ok {
				if data := extractGATTEventBytes(evPtr); len(data) > 0 {
					l.(*RC003Listener).sess.HandleAudio(data)
				}
			}
			return 0
		})
	})
}

func copyFromAddr(dst []byte, src uintptr) {
	if len(dst) == 0 || src == 0 {
		return
	}
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&dst[0])), src, uintptr(len(dst)))
}

func extractGATTEventBytes(evPtr uintptr) []byte {
	if evPtr == 0 {
		return nil
	}
	var hdr [24]byte
	copyFromAddr(hdr[:], evPtr)
	valuePtr := uintptr(uint64(hdr[16]) | uint64(hdr[17])<<8 | uint64(hdr[18])<<16 | uint64(hdr[19])<<24 |
		uint64(hdr[20])<<32 | uint64(hdr[21])<<40 | uint64(hdr[22])<<48 | uint64(hdr[23])<<56)
	if valuePtr == 0 {
		return nil
	}
	var szBuf [4]byte
	copyFromAddr(szBuf[:], valuePtr)
	sz := uint32(szBuf[0]) | uint32(szBuf[1])<<8 | uint32(szBuf[2])<<16 | uint32(szBuf[3])<<24
	if sz == 0 || sz > 4096 {
		return nil
	}
	out := make([]byte, sz)
	copyFromAddr(out, valuePtr+4)
	return out
}

type winGATTWriter struct {
	mu     sync.Mutex
	handle syscall.Handle
	txChar bthLEGattCharacteristic
	closed bool
}

func (w *winGATTWriter) WriteTX(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.handle == 0 || len(data) == 0 {
		return nil
	}
	buf := make([]byte, 4+len(data))
	*(*uint32)(unsafe.Pointer(&buf[0])) = uint32(len(data))
	copy(buf[4:], data)
	hr, _, _ := procGattSetCharVal.Call(
		uintptr(w.handle),
		uintptr(unsafe.Pointer(&w.txChar)),
		uintptr(unsafe.Pointer(&buf[0])),
		0,
		0,
	)
	if uint32(hr) != 0 && w.txChar.isWritableWithoutResponse != 0 {
		hr, _, _ = procGattSetCharVal.Call(
			uintptr(w.handle),
			uintptr(unsafe.Pointer(&w.txChar)),
			uintptr(unsafe.Pointer(&buf[0])),
			0,
			gattFlagWriteWithoutResponse,
		)
	}
	if uint32(hr) != 0 {
		return fmt.Errorf("ATVV WriteTX failed: hr=0x%08x", uint32(hr))
	}
	return nil
}

// RC003Listener maintains a live pure-Go Windows BLE GATT ATVV subscription
// against a paired Xiaomi Voice Remote 2 Pro (RC003) using bluetoothapis.dll.
type RC003Listener struct {
	mu      sync.Mutex
	path    string
	handle  syscall.Handle
	writer  *winGATTWriter
	sess    *ATVVSession
	token   uintptr
	ehCtl   uintptr
	ehAud   uintptr
	closed  bool
}

// Path returns the Windows BTHLEDEVICE interface path this listener is bound to.
func (l *RC003Listener) Path() string { return l.path }

// StopRecording requests MIC_CLOSE and emits the captured PCM clip if recording.
func (l *RC003Listener) StopRecording() {
	if l == nil || l.sess == nil {
		return
	}
	l.sess.Stop()
}

// CancelRecording requests MIC_CLOSE and discards any in-flight recording.
func (l *RC003Listener) CancelRecording() {
	if l == nil || l.sess == nil {
		return
	}
	l.sess.Cancel()
}

// OpenRC003ATVV connects to the ATVV GATT device interface path, subscribes to
// Control (AB5E0004) and Audio (AB5E0003) notifications, and sends GET_CAPS.
func OpenRC003ATVV(devPath string, cb ATVVCallbacks) (*RC003Listener, error) {
	if devPath == "" {
		return nil, fmt.Errorf("empty ATVV device path")
	}
	initGATTCallbacks()

	pUTF16, err := syscall.UTF16PtrFromString(devPath)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(pUTF16, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("open ATVV interface: %w", err)
	}
	cleanupHandle := true
	defer func() {
		if cleanupHandle {
			_ = syscall.CloseHandle(h)
		}
	}()

	var svcCount uint16
	procGattGetServices.Call(uintptr(h), 0, 0, uintptr(unsafe.Pointer(&svcCount)), 0)
	if svcCount == 0 {
		return nil, fmt.Errorf("ATVV service not exposed by device")
	}
	svcs := make([]bthLEGattService, svcCount)
	var actualSvcs uint16
	if hr, _, _ := procGattGetServices.Call(uintptr(h), uintptr(svcCount), uintptr(unsafe.Pointer(&svcs[0])), uintptr(unsafe.Pointer(&actualSvcs)), 0); uint32(hr) != 0 || actualSvcs == 0 {
		return nil, fmt.Errorf("BluetoothGATTGetServices failed: hr=0x%08x", uint32(hr))
	}

	var txChar, audChar, ctlChar bthLEGattCharacteristic
	var hasTX, hasAud, hasCtl bool
	for i := uint16(0); i < actualSvcs; i++ {
		var cc uint16
		procGattGetChars.Call(uintptr(h), uintptr(unsafe.Pointer(&svcs[i])), 0, 0, uintptr(unsafe.Pointer(&cc)), 0)
		if cc == 0 {
			continue
		}
		chars := make([]bthLEGattCharacteristic, cc)
		var actualChars uint16
		if hr, _, _ := procGattGetChars.Call(uintptr(h), uintptr(unsafe.Pointer(&svcs[i])), uintptr(cc), uintptr(unsafe.Pointer(&chars[0])), uintptr(unsafe.Pointer(&actualChars)), 0); uint32(hr) != 0 {
			continue
		}
		for _, ch := range chars[:actualChars] {
			switch ch.characteristicUUID.String() {
			case ATVVCharTXUUID:
				txChar, hasTX = ch, true
			case ATVVCharAudio:
				audChar, hasAud = ch, true
			case ATVVCharControl:
				ctlChar, hasCtl = ch, true
			}
		}
	}
	if !hasTX || !hasAud || !hasCtl {
		return nil, fmt.Errorf("ATVV characteristics incomplete (tx=%v aud=%v ctl=%v)", hasTX, hasAud, hasCtl)
	}

	writer := &winGATTWriter{handle: h, txChar: txChar}
	l := &RC003Listener{
		path:   devPath,
		handle: h,
		writer: writer,
		sess:   NewATVVSession(writer, cb),
		token:  gattNextToken.Add(1),
	}
	gattRegistry.Store(l.token, l)
	okReg := false
	defer func() {
		if !okReg {
			if l.ehCtl != 0 {
				procGattUnregEvt.Call(l.ehCtl, 0)
			}
			if l.ehAud != 0 {
				procGattUnregEvt.Call(l.ehAud, 0)
			}
			gattRegistry.Delete(l.token)
		}
	}()

	regCtl := bthLEGattValueChangedEventReg{numCharacteristics: 1, characteristics: [1]bthLEGattCharacteristic{ctlChar}}
	if hr, _, _ := procGattRegisterEvt.Call(uintptr(h), gattEvtValueChanged, uintptr(unsafe.Pointer(&regCtl)), gattCallbackCtl, l.token, uintptr(unsafe.Pointer(&l.ehCtl)), 0); uint32(hr) != 0 {
		return nil, fmt.Errorf("register ATVV control event failed: hr=0x%08x", uint32(hr))
	}
	regAud := bthLEGattValueChangedEventReg{numCharacteristics: 1, characteristics: [1]bthLEGattCharacteristic{audChar}}
	if hr, _, _ := procGattRegisterEvt.Call(uintptr(h), gattEvtValueChanged, uintptr(unsafe.Pointer(&regAud)), gattCallbackAud, l.token, uintptr(unsafe.Pointer(&l.ehAud)), 0); uint32(hr) != 0 {
		return nil, fmt.Errorf("register ATVV audio event failed: hr=0x%08x", uint32(hr))
	}

	for _, ch := range []bthLEGattCharacteristic{ctlChar, audChar} {
		if err := enableGATTNotify(h, ch); err != nil {
			return nil, err
		}
	}
	_ = l.sess.SendGetCaps()

	okReg = true
	cleanupHandle = false
	return l, nil
}

func enableGATTNotify(h syscall.Handle, ch bthLEGattCharacteristic) error {
	var dc uint16
	procGattGetDescs.Call(uintptr(h), uintptr(unsafe.Pointer(&ch)), 0, 0, uintptr(unsafe.Pointer(&dc)), 0)
	if dc == 0 {
		return fmt.Errorf("characteristic %s has no CCCD descriptor", ch.characteristicUUID)
	}
	descs := make([]bthLEGattDescriptor, dc)
	var actual uint16
	if hr, _, _ := procGattGetDescs.Call(uintptr(h), uintptr(unsafe.Pointer(&ch)), uintptr(dc), uintptr(unsafe.Pointer(&descs[0])), uintptr(unsafe.Pointer(&actual)), 0); uint32(hr) != 0 {
		return fmt.Errorf("BluetoothGATTGetDescriptors(%s) failed: hr=0x%08x", ch.characteristicUUID, uint32(hr))
	}
	for _, d := range descs[:actual] {
		if d.descriptorUUID.isShort(gattCCCDUUID) {
			val := bthLEGattDescriptorValue{
				descriptorType: gattDescTypeCCCD,
				descriptorUUID: d.descriptorUUID,
				isNotify:       1,
			}
			if hr, _, _ := procGattSetDescVal.Call(uintptr(h), uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&val)), 0); uint32(hr) != 0 {
				return fmt.Errorf("enable CCCD notify (%s) failed: hr=0x%08x", ch.characteristicUUID, uint32(hr))
			}
			return nil
		}
	}
	return fmt.Errorf("CCCD 0x2902 missing for %s", ch.characteristicUUID)
}

// Close unregisters GATT callbacks, stops any active recording, and closes the handle.
func (l *RC003Listener) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	ehCtl, ehAud, h, tok := l.ehCtl, l.ehAud, l.handle, l.token
	l.mu.Unlock()

	l.sess.ForceStop()
	l.writer.mu.Lock()
	l.writer.closed = true
	l.writer.mu.Unlock()

	if ehCtl != 0 {
		procGattUnregEvt.Call(ehCtl, 0)
	}
	if ehAud != 0 {
		procGattUnregEvt.Call(ehAud, 0)
	}
	gattRegistry.Delete(tok)
	if h != 0 {
		return syscall.CloseHandle(h)
	}
	return nil
}
