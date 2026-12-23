package voice

import (
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
)

// Xiaomi Bluetooth Voice Remote 2 Pro (RC003) & Google ATVV GATT constants.
const (
	RC003VendorID  uint16 = 0x2717
	RC003ProductID uint16 = 0x32B8

	ATVVServiceUUID = "ab5e0001-5a21-4f05-bc7d-af01f617b664"
	ATVVCharTXUUID  = "ab5e0002-5a21-4f05-bc7d-af01f617b664"
	ATVVCharAudio   = "ab5e0003-5a21-4f05-bc7d-af01f617b664"
	ATVVCharControl = "ab5e0004-5a21-4f05-bc7d-af01f617b664"

	// ATVV Host -> Remote commands (written to AB5E0002)
	ATVVCmdGetCaps  byte = 0x0A
	ATVVCmdMicOpen  byte = 0x0C
	ATVVCmdMicClose byte = 0x0D

	// ATVV Remote -> Host control notifications (from AB5E0004)
	ATVVEvtAudioStop    byte = 0x00
	ATVVEvtAudioStart   byte = 0x04
	ATVVEvtStartSearch  byte = 0x08
	ATVVEvtAudioSync    byte = 0x0A
	ATVVEvtCapsResponse byte = 0x0B

	// Codec bitflags returned in GET_CAPS / passed in MIC_OPEN.
	ATVVCodecADPCM8K  uint16 = 0x0001
	ATVVCodecADPCM16K uint16 = 0x0002
)

// RemoteStatus describes the pairing/connection state of a Xiaomi RC003 remote.
type RemoteStatus struct {
	Paired    bool   `json:"paired"`
	Connected bool   `json:"connected"`
	Name      string `json:"name,omitempty"`
	Battery   int    `json:"battery,omitempty"`
	ATVVPath  string `json:"atvv_path,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

func isRC003Device(name, instanceID string) bool {
	low := strings.ToLower(name)
	if strings.Contains(low, "rc003") || strings.Contains(low, "xmrm") ||
		strings.Contains(low, "xiaomi") || strings.Contains(low, "mi rc") ||
		strings.Contains(name, "小米") {
		return true
	}
	idLow := strings.ToLower(instanceID)
	if strings.Contains(idLow, strings.ToLower(ATVVServiceUUID)) {
		return true
	}
	return strings.Contains(idLow, "2717") && strings.Contains(idLow, "32b8")
}

func formatRC003Detail(connected, hasATVV bool, battery int) string {
	bat := ""
	if battery > 0 && battery <= 100 {
		bat = fmt.Sprintf(" · %d%%", battery)
	}
	if connected {
		if hasATVV {
			return fmt.Sprintf("已连接%s（ATVV 就绪）", bat)
		}
		return fmt.Sprintf("已连接%s（BLE HID）", bat)
	}
	if hasATVV {
		return fmt.Sprintf("已配对，未连接%s（按任意键唤醒遥控器）", bat)
	}
	return fmt.Sprintf("已配对%s（等待连接）", bat)
}

// GATTWriter sends ATVV commands to AB5E0002 (Write / WriteWithoutResponse).
type GATTWriter interface {
	WriteTX(data []byte) error
}

// ATVVCallbacks receives decoded voice lifecycle events and RC003 confirm triggers.
type ATVVCallbacks struct {
	OnVoiceStart func()
	OnPCM        func(samples []int16, rms float32)
	OnVoiceStop  func(clip AudioClip)
	OnConfirmKey func()
	OnError      func(err error)
}

// ATVVSession implements the Google Android TV Voice-over-BLE protocol state
// machine used by Xiaomi Remote 2 Pro (RC003). It is OS-independent so unit
// tests can exercise every packet sequence directly without Bluetooth hardware.
type ATVVSession struct {
	mu        sync.Mutex
	tx        GATTWriter
	cb        ATVVCallbacks
	dec       ADPCMDecoder
	recording bool
	codec     uint16
	pcm       []int16
}

// NewATVVSession creates a state machine bound to tx and cb.
func NewATVVSession(tx GATTWriter, cb ATVVCallbacks) *ATVVSession {
	return &ATVVSession{
		tx:    tx,
		cb:    cb,
		dec:   ADPCMDecoder{HighNibbleFirst: true},
		codec: ATVVCodecADPCM16K,
	}
}

// SendGetCaps requests codec/frame capabilities after subscribing to AB5E0003/0004.
func (a *ATVVSession) SendGetCaps() error {
	if a.tx == nil {
		return nil
	}
	// GET_CAPS (0x0A), protocol v1.0, supported codecs: ADPCM 16kHz + 8kHz.
	return a.tx.WriteTX([]byte{ATVVCmdGetCaps, 0x01, 0x00, 0x00, 0x03})
}

// HandleControl processes one notification packet from AB5E0004.
func (a *ATVVSession) HandleControl(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	switch pkt[0] {
	case ATVVEvtCapsResponse:
		if len(pkt) >= 5 {
			codecs := binary.BigEndian.Uint16(pkt[3:5])
			a.mu.Lock()
			if codecs&ATVVCodecADPCM16K != 0 {
				a.codec = ATVVCodecADPCM16K
			} else if codecs&ATVVCodecADPCM8K != 0 {
				a.codec = ATVVCodecADPCM8K
			}
			a.mu.Unlock()
		}
	case ATVVEvtStartSearch:
		// Remote voice button pressed -> request MIC_OPEN with negotiated codec.
		a.mu.Lock()
		codec := a.codec
		tx := a.tx
		a.mu.Unlock()
		if tx != nil {
			cmd := []byte{ATVVCmdMicOpen, byte(codec >> 8), byte(codec)}
			if err := tx.WriteTX(cmd); err != nil && a.cb.OnError != nil {
				a.cb.OnError(err)
			}
		}
	case ATVVEvtAudioStart:
		a.mu.Lock()
		a.recording = true
		a.dec.Reset()
		a.pcm = a.pcm[:0]
		cb := a.cb.OnVoiceStart
		a.mu.Unlock()
		if cb != nil {
			cb()
		}
	case ATVVEvtAudioSync:
		// Sync frame format: [0x0A, codec, frameLo, frameHi, predHi, predLo, stepIndex]
		if len(pkt) >= 7 {
			pred := int16(binary.BigEndian.Uint16(pkt[4:6]))
			stepIdx := int(pkt[6])
			a.mu.Lock()
			a.dec.SetState(pred, stepIdx)
			a.mu.Unlock()
		}
	case ATVVEvtAudioStop:
		a.stopAndEmit(true)
	}
}

// HandleAudio processes one compressed IMA ADPCM packet from AB5E0003.
func (a *ATVVSession) HandleAudio(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	a.mu.Lock()
	if !a.recording {
		a.mu.Unlock()
		return
	}
	// Strip ATVV v1.0 6-byte header if present (codec packet layout: 2-byte seq + 1-byte id + 2-byte pred + 1-byte step).
	payload := pkt
	if len(pkt) > 6 && (pkt[0] == 0x00 && pkt[1] == 0x00 && pkt[2] == 0x00) {
		payload = pkt[3:]
	}
	samples := a.dec.Decode(payload)
	a.pcm = append(a.pcm, samples...)
	cb := a.cb.OnPCM
	a.mu.Unlock()
	if cb != nil && len(samples) > 0 {
		cb(samples, CalcRMS(samples))
	}
}

// ForceStop ends an active remote capture (e.g. BLE disconnect or timeout).
func (a *ATVVSession) ForceStop() {
	a.stopAndEmit(false)
}

func (a *ATVVSession) stopAndEmit(sendClose bool) {
	a.mu.Lock()
	if !a.recording {
		a.mu.Unlock()
		return
	}
	a.recording = false
	sr := DefaultSampleRate
	if a.codec == ATVVCodecADPCM8K {
		sr = 8000
	}
	pcm := make([]int16, len(a.pcm))
	copy(pcm, a.pcm)
	a.pcm = a.pcm[:0]
	tx := a.tx
	cb := a.cb.OnVoiceStop
	a.mu.Unlock()

	if sendClose && tx != nil {
		_ = tx.WriteTX([]byte{ATVVCmdMicClose})
	}
	if cb != nil {
		cb(AudioClip{PCM: pcm, SampleRate: sr})
	}
}

// TriggerConfirm fires when the RC003 OK/Confirm button is pressed.
func (a *ATVVSession) TriggerConfirm() {
	if a.cb.OnConfirmKey != nil {
		a.cb.OnConfirmKey()
	}
}

// IsRecording reports whether the remote is currently streaming audio.
func (a *ATVVSession) IsRecording() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.recording
}
