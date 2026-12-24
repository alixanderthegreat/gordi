package voice

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWAV(t *testing.T) {
	samples := []byte{1, 0, 2, 0, 3, 0}
	good := makeWAV(micFormat(), samples)
	if len(good) != 44+len(samples) || binary.LittleEndian.Uint32(good[4:]) != uint32(len(good)-8) {
		t.Errorf("%d bytes, said to be %d", len(good), binary.LittleEndian.Uint32(good[4:])+8)
	}
	streamed := bytes.Clone(good) // made while it is sent: no lengths yet
	copy(streamed[4:], "\xff\xff\xff\xff")
	copy(streamed[40:], "\xff\xff\xff\xff")
	noted := append(bytes.Clone(good[:36]), "LIST\x03\x00\x00\x00abc\x00"...) // a chunk of an odd length, filled up
	noted = append(noted, good[36:]...)
	for name, wav := range map[string][]byte{"as made": good, "streamed": streamed, "with a note": noted} {
		format, got, err := readWAV(wav)
		if err != nil || !bytes.Equal(format, micFormat()) || !bytes.Equal(got, samples) {
			t.Errorf("%s: %v %v %v", name, format, got, err)
		}
	}
	for name, bad := range map[string][]byte{"empty": nil, "Opus": []byte("OggS and more than that"), "no sound": good[:36], "no format": append(bytes.Clone(good[:12]), good[36:]...), "cut short": good[:15]} {
		if _, _, err := readWAV(bad); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}
