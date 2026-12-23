package voice

// IMA / DVI ADPCM tables (standard 89-entry step table and 16-entry index table).
var imaStepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17,
	19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
	50, 55, 60, 66, 73, 80, 88, 97, 107, 118,
	130, 143, 157, 173, 190, 209, 230, 253, 279, 307,
	337, 371, 408, 449, 494, 544, 598, 658, 724, 796,
	876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066,
	2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358,
	5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899,
	15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

var imaIndexTable = [16]int{
	-1, -1, -1, -1, 2, 4, 6, 8,
	-1, -1, -1, -1, 2, 4, 6, 8,
}

// ADPCMDecoder decodes 4-bit IMA/DVI ADPCM audio (used by Google ATVV / Xiaomi
// RC003 voice remotes) into signed 16-bit mono PCM samples.
type ADPCMDecoder struct {
	Predictor       int
	StepIndex       int
	HighNibbleFirst bool
}

// Reset clears the decoder state for a new recording session.
func (d *ADPCMDecoder) Reset() {
	d.Predictor = 0
	d.StepIndex = 0
}

// SetState applies an ATVV AUDIO_SYNC frame's predictor and step index.
func (d *ADPCMDecoder) SetState(predictor int16, stepIndex int) {
	d.Predictor = int(predictor)
	if stepIndex < 0 {
		stepIndex = 0
	} else if stepIndex > 88 {
		stepIndex = 88
	}
	d.StepIndex = stepIndex
}

// Decode converts compressed ADPCM bytes into signed 16-bit PCM samples.
func (d *ADPCMDecoder) Decode(data []byte) []int16 {
	if len(data) == 0 {
		return nil
	}
	out := make([]int16, 0, len(data)*2)
	for _, b := range data {
		if d.HighNibbleFirst {
			out = append(out, d.decodeNibble((b>>4)&0x0F))
			out = append(out, d.decodeNibble(b&0x0F))
		} else {
			out = append(out, d.decodeNibble(b&0x0F))
			out = append(out, d.decodeNibble((b>>4)&0x0F))
		}
	}
	return out
}

func (d *ADPCMDecoder) decodeNibble(nibble byte) int16 {
	step := imaStepTable[d.StepIndex]
	diff := step >> 3
	if nibble&0x04 != 0 {
		diff += step
	}
	if nibble&0x02 != 0 {
		diff += step >> 1
	}
	if nibble&0x01 != 0 {
		diff += step >> 2
	}
	if nibble&0x08 != 0 {
		d.Predictor -= diff
	} else {
		d.Predictor += diff
	}
	if d.Predictor > 32767 {
		d.Predictor = 32767
	} else if d.Predictor < -32768 {
		d.Predictor = -32768
	}
	d.StepIndex += imaIndexTable[nibble&0x0F]
	if d.StepIndex < 0 {
		d.StepIndex = 0
	} else if d.StepIndex > 88 {
		d.StepIndex = 88
	}
	return int16(d.Predictor)
}

// EncodeIMAADPCM encodes PCM16 samples into 4-bit IMA ADPCM (mainly for unit
// testing round-trip accuracy).
func EncodeIMAADPCM(pcm []int16, highNibbleFirst bool) []byte {
	if len(pcm) == 0 {
		return nil
	}
	predictor := 0
	stepIndex := 0
	encodeNibble := func(sample int16) byte {
		diff := int(sample) - predictor
		var nibble byte
		if diff < 0 {
			nibble = 0x08
			diff = -diff
		}
		step := imaStepTable[stepIndex]
		delta := step >> 3
		if diff >= step {
			nibble |= 0x04
			diff -= step
			delta += step
		}
		if diff >= step>>1 {
			nibble |= 0x02
			diff -= step >> 1
			delta += step >> 1
		}
		if diff >= step>>2 {
			nibble |= 0x01
			delta += step >> 2
		}
		if nibble&0x08 != 0 {
			predictor -= delta
		} else {
			predictor += delta
		}
		if predictor > 32767 {
			predictor = 32767
		} else if predictor < -32768 {
			predictor = -32768
		}
		stepIndex += imaIndexTable[nibble&0x0F]
		if stepIndex < 0 {
			stepIndex = 0
		} else if stepIndex > 88 {
			stepIndex = 88
		}
		return nibble
	}
	out := make([]byte, 0, (len(pcm)+1)/2)
	for i := 0; i < len(pcm); i += 2 {
		n0 := encodeNibble(pcm[i])
		var n1 byte
		if i+1 < len(pcm) {
			n1 = encodeNibble(pcm[i+1])
		}
		if highNibbleFirst {
			out = append(out, (n0<<4)|n1)
		} else {
			out = append(out, (n1<<4)|n0)
		}
	}
	return out
}
