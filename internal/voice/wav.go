package voice

import (
	"encoding/binary"
	"errors"
)

// micRate is what Whisper wants: 16 kHz, one channel, 16 bits.
const micRate = 16000

// micFormat is a WAV's "fmt " chunk for that, which is Windows' WAVEFORMATEX without its last field.
func micFormat() []byte {
	f := make([]byte, 16)
	binary.LittleEndian.PutUint16(f, 1) // PCM
	binary.LittleEndian.PutUint16(f[2:], 1)
	binary.LittleEndian.PutUint32(f[4:], micRate)
	binary.LittleEndian.PutUint32(f[8:], micRate*2)
	binary.LittleEndian.PutUint16(f[12:], 2)
	binary.LittleEndian.PutUint16(f[14:], 16)
	return f
}

// makeWAV is a WAV file of samples in format.
func makeWAV(format, samples []byte) []byte {
	chunk := func(b []byte, name string, data []byte) []byte {
		b = binary.LittleEndian.AppendUint32(append(b, name...), uint32(len(data)))
		return append(b, data...)
	}
	return chunk(nil, "RIFF", chunk(chunk([]byte("WAVE"), "fmt ", format), "data", samples))
}

// readWAV gives a WAV file's "fmt " chunk and its samples. A server that sends a WAV while it makes it can't say
// how long it is, so a length past the end means up to the end.
func readWAV(b []byte) (format, samples []byte, err error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, nil, errors.New("not a WAV")
	}
	for b = b[12:]; len(b) >= 8; {
		name, size := string(b[:4]), uint64(binary.LittleEndian.Uint32(b[4:]))
		b = b[8:]
		data := b[:min(size, uint64(len(b)))]
		switch name {
		case "fmt ":
			format = data
		case "data":
			if len(format) < 16 {
				return nil, nil, errors.New("a WAV that doesn't say its format")
			}
			return format, data, nil
		}
		b = b[min(size+size%2, uint64(len(b))):]
	}
	return nil, nil, errors.New("a WAV with no sound")
}
