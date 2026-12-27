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
	mu         sync.Mutex
	tx         GATTWriter
	cb         ATVVCallbacks
	dec        ADPCMDecoder
	recording  bool
	protoMajor byte
	protoMinor byte
	frameSize  int
	codec      uint16
	frameBuf   []byte
	pcm        []int16
}

// NewATVVSession creates a state machine bound to tx and cb.
func NewATVVSession(tx GATTWriter, cb ATVVCallbacks) *ATVVSession {
	return &ATVVSession{
		tx:         tx,
		cb:         cb,
		dec:        ADPCMDecoder{HighNibbleFirst: true},
		protoMajor: 1,
		protoMinor: 0,
		codec:      ATVVCodecADPCM16K,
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
			major, minor := pkt[1], pkt[2]
			// ATVV v1.0+ layout: [0x0B, major, minor, codecs(1B), assistantModel(1B), frameSize(2B BE), extra(2B)]
			// ATVV v0.4  layout: [0x0B, 0x00, 0x04, codecs(2B BE), bytesPerFrame(2B BE), bytesPerChar(2B BE)]
			// Note: if major>=1 and pkt[3]==0, fall back to 2-byte big-endian codecs for legacy quirk devices.
			var codecs uint16
			if major >= 1 && pkt[3] != 0 {
				codecs = uint16(pkt[3])
			} else {
				codecs = binary.BigEndian.Uint16(pkt[3:5])
			}
			frameSize := 0
			if len(pkt) >= 7 {
				frameSize = int(binary.BigEndian.Uint16(pkt[5:7]))
			}
			a.mu.Lock()
			a.protoMajor = major
			a.protoMinor = minor
			a.frameSize = frameSize
			if codecs&ATVVCodecADPCM16K != 0 {
				a.codec = ATVVCodecADPCM16K
			} else if codecs&ATVVCodecADPCM8K != 0 {
				a.codec = ATVVCodecADPCM8K
			}
			a.mu.Unlock()
		}
	case ATVVEvtStartSearch:
		// Remote voice button pressed (PTT / v0.4) -> request MIC_OPEN.
		a.mu.Lock()
		codec := a.codec
		major := a.protoMajor
		tx := a.tx
		a.mu.Unlock()
		if tx != nil {
			var cmd []byte
			if major >= 1 {
				cmd = []byte{ATVVCmdMicOpen, 0x00}
			} else {
				cmd = []byte{ATVVCmdMicOpen, byte(codec >> 8), byte(codec)}
			}
			if err := tx.WriteTX(cmd); err != nil && a.cb.OnError != nil {
				a.cb.OnError(err)
			}
		}
	case ATVVEvtAudioStart:
		// ATVV v1.0 AUDIO_START layout: [0x04, reason, codec, stream_id]
		// Authoritatively adopt the codec byte when present (e.g. 0x02 = 16kHz ADPCM).
		a.mu.Lock()
		if len(pkt) >= 3 {
			switch uint16(pkt[2]) {
			case ATVVCodecADPCM16K:
				a.codec = ATVVCodecADPCM16K
			case ATVVCodecADPCM8K:
				a.codec = ATVVCodecADPCM8K
			}
		}
		a.recording = true
		a.dec.Reset()
		a.frameBuf = a.frameBuf[:0]
		a.pcm = a.pcm[:0]
		cb := a.cb.OnVoiceStart
		a.mu.Unlock()
		if cb != nil {
			cb()
		}
	case ATVVEvtAudioSync:
		// ATVV v1.0 sync: [0x0A, codec, frameLo, frameHi, predHi, predLo, stepIndex] (7B)
		// or compact 6B variant: [0x0A, codec, frameNum, predHi, predLo, stepIndex].
		if len(pkt) >= 7 {
			pred := int16(binary.BigEndian.Uint16(pkt[4:6]))
			stepIdx := int(pkt[6])
			a.mu.Lock()
			a.dec.SetState(pred, stepIdx)
			a.mu.Unlock()
		} else if len(pkt) == 6 {
			pred := int16(binary.BigEndian.Uint16(pkt[3:5]))
			stepIdx := int(pkt[5])
			a.mu.Lock()
			a.dec.SetState(pred, stepIdx)
			a.mu.Unlock()
		}
	case ATVVEvtAudioStop:
		// Remote already stopped streaming; do not echo MIC_CLOSE back (which causes
		// Xiaomi RC003 to emit redundant 0x0000 AUDIO_STOP replies).
		a.stopAndEmit(false, true)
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
	var samples []int16
	if a.frameSize == 134 {
		// ATVV v0.4 framed ADPCM: 134-byte frame = 2B seq + 1B id + 2B BE predictor + 1B step + 128B ADPCM.
		a.frameBuf = append(a.frameBuf, pkt...)
		for len(a.frameBuf) >= 134 {
			fr := a.frameBuf[:134]
			pred := int16(binary.BigEndian.Uint16(fr[3:5]))
			step := int(fr[5])
			a.dec.SetState(pred, step)
			dec := a.dec.Decode(fr[6:134])
			samples = append(samples, dec...)
			a.frameBuf = a.frameBuf[134:]
		}
	} else {
		// ATVV v1.0 raw ADPCM stream (e.g. Xiaomi RC003 120-byte packets, headerless).
		samples = a.dec.Decode(pkt)
	}
	a.pcm = append(a.pcm, samples...)
	cb := a.cb.OnPCM
	a.mu.Unlock()
	if cb != nil && len(samples) > 0 {
		cb(samples, CalcRMS(samples))
	}
}

// Stop ends an active remote capture by sending MIC_CLOSE and emitting the clip.
func (a *ATVVSession) Stop() {
	a.stopAndEmit(true, true)
}

// Cancel ends an active remote capture by sending MIC_CLOSE without emitting a clip.
func (a *ATVVSession) Cancel() {
	a.stopAndEmit(true, false)
}

// ForceStop ends an active remote capture (e.g. BLE disconnect or shutdown).
func (a *ATVVSession) ForceStop() {
	a.stopAndEmit(false, true)
}

func (a *ATVVSession) stopAndEmit(sendClose, emit bool) {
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
	var pcm []int16
	if emit {
		pcm = make([]int16, len(a.pcm))
		copy(pcm, a.pcm)
	}
	a.pcm = a.pcm[:0]
	a.frameBuf = a.frameBuf[:0]
	tx := a.tx
	cb := a.cb.OnVoiceStop
	a.mu.Unlock()

	if sendClose && tx != nil {
		_ = tx.WriteTX([]byte{ATVVCmdMicClose})
	}
	if emit && cb != nil {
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
