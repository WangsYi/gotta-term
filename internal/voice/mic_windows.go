//go:build windows

package voice

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

var (
	winmmDLL               = syscall.NewLazyDLL("winmm.dll")
	procWaveInOpen         = winmmDLL.NewProc("waveInOpen")
	procWaveInPrepareHdr   = winmmDLL.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHdr = winmmDLL.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer    = winmmDLL.NewProc("waveInAddBuffer")
	procWaveInStart        = winmmDLL.NewProc("waveInStart")
	procWaveInStop         = winmmDLL.NewProc("waveInStop")
	procWaveInReset        = winmmDLL.NewProc("waveInReset")
	procWaveInClose        = winmmDLL.NewProc("waveInClose")
)

const (
	waveMapper     = ^uintptr(0) // WAVE_MAPPER (0xFFFFFFFF)
	waveFormatPCM  = 1
	callbackNull   = 0
	whdrDone       = 0x00000001
	micChunkBytes  = 3200 // 100ms at 16kHz mono 16-bit
	micBufferCount = 4
)

type waveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

type waveHdr struct {
	lpData          *byte
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          *waveHdr
	reserved        uintptr
}

// SystemMic captures 16kHz mono PCM16 directly via Windows winmm.dll waveIn
// (pure Go, CGO_ENABLED=0, zero third-party audio drivers).
type SystemMic struct {
	mu      sync.Mutex
	running bool
	handle  uintptr
	stopCh  chan struct{}
	doneCh  chan struct{}
	pcm     []int16
	onPCM   func([]int16)
}

func NewSystemMic() *SystemMic { return &SystemMic{} }
func (m *SystemMic) Name() string {
	return "System Microphone"
}

func (m *SystemMic) Start(onPCM func([]int16)) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	wfx := waveFormatEx{
		wFormatTag:      waveFormatPCM,
		nChannels:       1,
		nSamplesPerSec:  DefaultSampleRate,
		nAvgBytesPerSec: DefaultSampleRate * 2,
		nBlockAlign:     2,
		wBitsPerSample:  16,
	}
	var hwi uintptr
	r1, _, _ := procWaveInOpen.Call(
		uintptr(unsafe.Pointer(&hwi)),
		waveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		0,
		0,
		callbackNull,
	)
	if r1 != 0 {
		m.mu.Unlock()
		return fmt.Errorf("waveInOpen failed (mmresult=%d)", r1)
	}
	bufs := make([][]byte, micBufferCount)
	hdrs := make([]waveHdr, micBufferCount)
	for i := 0; i < micBufferCount; i++ {
		bufs[i] = make([]byte, micChunkBytes)
		hdrs[i] = waveHdr{
			lpData:         &bufs[i][0],
			dwBufferLength: micChunkBytes,
		}
		if r, _, _ := procWaveInPrepareHdr.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i])); r != 0 {
			_, _, _ = procWaveInClose.Call(hwi)
			m.mu.Unlock()
			return fmt.Errorf("waveInPrepareHeader failed (mmresult=%d)", r)
		}
		if r, _, _ := procWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i])); r != 0 {
			_, _, _ = procWaveInClose.Call(hwi)
			m.mu.Unlock()
			return fmt.Errorf("waveInAddBuffer failed (mmresult=%d)", r)
		}
	}
	if r, _, _ := procWaveInStart.Call(hwi); r != 0 {
		_, _, _ = procWaveInClose.Call(hwi)
		m.mu.Unlock()
		return fmt.Errorf("waveInStart failed (mmresult=%d)", r)
	}
	m.handle = hwi
	m.running = true
	m.onPCM = onPCM
	m.pcm = m.pcm[:0]
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	m.stopCh = stopCh
	m.doneCh = doneCh
	m.mu.Unlock()

	go m.pump(hwi, bufs, hdrs, stopCh, doneCh)
	return nil
}

func (m *SystemMic) pump(hwi uintptr, bufs [][]byte, hdrs []waveHdr, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	drain := func(requeue bool) {
		for i := range hdrs {
			if hdrs[i].dwFlags&whdrDone == 0 {
				continue
			}
			n := int(hdrs[i].dwBytesRecorded) / 2
			if n > 0 {
				samples := make([]int16, n)
				raw := bufs[i][:n*2]
				for j := 0; j < n; j++ {
					samples[j] = int16(uint16(raw[j*2]) | uint16(raw[j*2+1])<<8)
				}
				m.mu.Lock()
				m.pcm = append(m.pcm, samples...)
				cb := m.onPCM
				m.mu.Unlock()
				if cb != nil {
					cb(samples)
				}
			}
			hdrs[i].dwBytesRecorded = 0
			hdrs[i].dwFlags &^= whdrDone
			if requeue {
				_, _, _ = procWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i]))
			}
		}
	}

	ticker := syscall.Handle(0)
	_ = ticker
	for {
		select {
		case <-stopCh:
			_, _, _ = procWaveInStop.Call(hwi)
			_, _, _ = procWaveInReset.Call(hwi)
			drain(false)
			for i := range hdrs {
				_, _, _ = procWaveInUnprepareHdr.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), unsafe.Sizeof(hdrs[i]))
			}
			_, _, _ = procWaveInClose.Call(hwi)
			return
		default:
			drain(true)
			sleepMillis(20)
		}
	}
}

func (m *SystemMic) Stop() ([]int16, error) {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return nil, nil
	}
	stopCh := m.stopCh
	doneCh := m.doneCh
	m.running = false
	m.handle = 0
	m.mu.Unlock()

	close(stopCh)
	<-doneCh

	m.mu.Lock()
	out := make([]int16, len(m.pcm))
	copy(out, m.pcm)
	m.pcm = m.pcm[:0]
	m.mu.Unlock()
	return out, nil
}
