package tools

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// noise is loudness by the second: each number for one second.
func noise(perSecond ...float64) []float64 {
	var all []float64
	for _, l := range perSecond {
		for range windowsPerSecond {
			all = append(all, l)
		}
	}
	return all
}

func repeat(l float64, n int) []float64 {
	all := make([]float64, n)
	for i := range all {
		all[i] = l
	}
	return all
}

func TestFindSpeech(t *testing.T) {
	const s, pad = windowsPerSecond, padWindows
	click := noise(0, 0, 0)
	click[70] = 0.5
	for name, tc := range map[string]struct {
		loud []float64
		want [][2]int
	}{
		"nothing":                    {nil, nil},
		"silence":                    {noise(0, 0, 0), nil},
		"hiss alone":                 {noise(0.001, 0.001, 0.001), nil},
		"a click":                    {click, nil},
		"two parts, over a hum":      {noise(0.01, 0.2, 0.2, 0.2, 0.2, 0.01, 0.01, 0.2, 0.2, 0.2), [][2]int{{s - pad, 5*s + pad}, {7*s - pad, 10 * s}}},
		"a short one joins the next": {noise(0.2, 0, 0.2, 0.2, 0.2), [][2]int{{0, 5 * s}}},
		"but not one far off":        {noise(0.2, 0, 0, 0, 0, 0.2, 0.2), [][2]int{{0, s + pad}, {5*s - pad, 7 * s}}},
	} {
		if got := findSpeech(tc.loud); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// TestFindSpeechCutsALongOne: with no pause in it, at its quietest, and nothing is lost or heard twice.
func TestFindSpeechCutsALongOne(t *testing.T) {
	loud := repeat(0.2, 70*windowsPerSecond)
	loud[20*windowsPerSecond] = 0.1
	got := findSpeech(loud)
	if len(got) < 3 || got[0] != [2]int{0, 20 * windowsPerSecond} || got[len(got)-1][1] != len(loud) {
		t.Fatalf("got %v", got)
	}
	for i, s := range got {
		if s[1]-s[0] > mostSpeech || i > 0 && s[0] != got[i-1][1] {
			t.Errorf("stretch %d: %v", i, got)
		}
	}
}

func TestLoudness(t *testing.T) {
	pcm := make([]byte, 2*(windowSamples+10)+1) // a window, a part of one, and half a sample
	for i := range windowSamples {
		v := int16(16384)
		if i%2 == 1 {
			v = -v
		}
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(v))
	}
	if got := loudness(pcm); !reflect.DeepEqual(got, []float64{0.5, 0}) {
		t.Errorf("got %v", got)
	}
}

// TestLoadSound: the sound's times are the pictures', though it starts after them.
func TestLoadSound(t *testing.T) {
	path := makeVideo(t, "a.mkv", "-f", "lavfi", "-i", "color=red:s=64x64:d=8", "-itsoffset", "2", "-f", "lavfi", "-i", "sine=d=1.5",
		"-c:v", "mjpeg", "-c:a", "pcm_s16le")
	got, ok, err := LoadSound(context.Background(), path)
	if err != nil || !ok || len(got) != 1 || got[0].Start < 1.7 || got[0].Start > 1.9 {
		t.Fatalf("%d stretches, %v, %v", len(got), ok, err)
	}
	wav := filepath.Join(t.TempDir(), "s.wav")
	os.WriteFile(wav, got[0].WAV, 0o644)
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,sample_rate,channels", "-of", "csv=p=0", wav).Output()
	if err != nil || string(out) != "pcm_s16le,16000,1\n" {
		t.Errorf("the WAV is %q, %v", out, err)
	}
}

func TestLoadSoundOfAMuteVideo(t *testing.T) {
	path := makeVideo(t, "a.mkv", "-f", "lavfi", "-i", "color=red:s=64x64:d=1", "-c:v", "mjpeg")
	if got, ok, err := LoadSound(context.Background(), path); got != nil || ok || err != nil {
		t.Errorf("%v, %v, %v", got, ok, err)
	}
}
