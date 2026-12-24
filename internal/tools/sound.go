package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
)

// sound.go: what is heard in a video, cut at its pauses. A transcription service gives the words of
// a file and not when they were said, so each stretch of speech goes to it as a file of its own.

const (
	soundRate = 16000 // samples a second: what Whisper hears
	// Sound is weighed a window at a time.
	windowsPerSecond = 50
	windowSamples    = soundRate / windowsPerSecond

	pauseWindows = windowsPerSecond * 6 / 10 // quiet this long is a pause
	leastSpeech  = windowsPerSecond * 3      // a stretch goes on past a pause until it is this long: a word alone is hard to hear
	mostSpeech   = windowsPerSecond * 28     // Whisper hears 30 s at a time
	padWindows   = windowsPerSecond / 5      // kept around a stretch, so its first and last sounds are whole
	blipWindows  = windowsPerSecond / 5      // a shorter sound by itself, such as a click, isn't speech

	quietest = 0.002 // sound under this is silence, however quiet the rest is
)

// Stretch is a part of a video's sound with something in it.
type Stretch struct {
	Start float64 // seconds into the video
	WAV   []byte
}

// LoadSound gives the stretches of the video at path that may have speech in them. ok is false when
// the video has no sound at all; a silent one has no stretches.
func LoadSound(ctx context.Context, path string) (stretches []Stretch, ok bool, err error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, videoTimeout)
	defer cancel()
	has, err := runVideo(ctx, "ffprobe", "-v", "error", "-format_whitelist", videoFormats, "-select_streams", "a:0",
		"-show_entries", "stream=index", "-of", "csv=p=0", "file:"+full)
	if err != nil || strings.TrimSpace(has) == "" {
		return nil, false, err
	}
	// first_pts and async put silence where the sound starts late or has a gap, so its times are the pictures'.
	raw, err := runVideo(ctx, "ffmpeg", "-v", "error", "-nostdin", "-format_whitelist", videoFormats, "-i", "file:"+full,
		"-map", "0:a:0", "-af", "aresample=async=1:first_pts=0", "-t", fmt.Sprint(MaxVideoSeconds),
		"-ar", fmt.Sprint(soundRate), "-ac", "1", "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	if err != nil {
		return nil, true, err
	}
	pcm := []byte(raw)
	for _, s := range findSpeech(loudness(pcm)) {
		from, to := s[0]*windowSamples*2, min(s[1]*windowSamples*2, len(pcm)&^1)
		stretches = append(stretches, Stretch{Start: float64(s[0]) / windowsPerSecond, WAV: wavFile(pcm[from:to])})
	}
	return stretches, true, nil
}

// loudness is the root mean square of each window of 16-bit samples, from 0 to 1.
func loudness(pcm []byte) []float64 {
	var all []float64
	for len(pcm) >= 2 {
		n := min(len(pcm)/2, windowSamples)
		sum := 0.0
		for i := range n {
			v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
			sum += v * v
		}
		all = append(all, math.Sqrt(sum/float64(n)))
		pcm = pcm[2*n:]
	}
	return all
}

// findSpeech gives the stretches, as first window and the one after the last, in order and apart.
func findSpeech(loud []float64) [][2]int {
	if len(loud) == 0 {
		return nil
	}
	sorted := slices.Sorted(slices.Values(loud))
	// Quiet is a tenth of the loud parts, so a poor microphone's hum counts as quiet.
	limit := max(sorted[len(sorted)*95/100]/10, quietest)

	var sounds [][2]int // apart by a pause
	for i, l := range loud {
		if l < limit {
			continue
		}
		if n := len(sounds); n > 0 && i-sounds[n-1][1] < pauseWindows {
			sounds[n-1][1] = i + 1
		} else {
			sounds = append(sounds, [2]int{i, i + 1})
		}
	}
	var out [][2]int
	for _, s := range sounds {
		if n := len(out); n > 0 && out[n-1][1]-out[n-1][0] < leastSpeech && s[0]-out[n-1][1] < leastSpeech && s[1]-out[n-1][0] <= mostSpeech {
			out[n-1][1] = s[1]
			continue
		}
		out = append(out, s)
	}
	var cut [][2]int
	for _, s := range out {
		if s[1]-s[0] < blipWindows {
			continue
		}
		for s[1]-s[0] > mostSpeech { // no pause in it: cut where it is quietest, in the later half
			at := s[0] + mostSpeech/2
			for i := at; i < s[0]+mostSpeech; i++ {
				if loud[i] < loud[at] {
					at = i
				}
			}
			cut = append(cut, [2]int{s[0], at})
			s[0] = at
		}
		cut = append(cut, s)
	}
	for i := range cut {
		from, to := 0, len(loud)
		if i > 0 {
			from = cut[i-1][1]
		}
		if i+1 < len(cut) {
			to = cut[i+1][0]
		}
		cut[i] = [2]int{max(cut[i][0]-padWindows, from), min(cut[i][1]+padWindows, to)}
	}
	return cut
}

// wavFile is 16-bit mono samples as a WAV file.
func wavFile(pcm []byte) []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, struct {
		Size             uint32
		Format, Channels uint16
		Rate, Bytes      uint32
		Block, Bits      uint16
	}{16, 1, 1, soundRate, soundRate * 2, 2, 16})
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}
