package voice

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/alixanderthegreat/gordi/internal/paths"
)

// sample.go: a sample of the user's voice, so that a live conversation hears nobody else. It is theirs alone to make and to
// delete, it is in a file that only they can read, and it goes nowhere but to the server of a live conversation.

// SampleLength is how long to read for one, and sampleLeast how much of that must be speech.
const (
	SampleLength = 12 * time.Second
	sampleLeast  = 4 * time.Second
)

func samplePath() string { return filepath.Join(paths.StateDir(), "live-voice.wav") }

// KeepSample keeps the recording at path as the user's voice, in place of an older one.
func KeepSample(path string) error {
	wav, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	format, pcm, err := readWAV(wav)
	if err != nil {
		return err
	}
	if !bytes.Equal(format[:16], micFormat()) {
		return errors.New("the recording isn't 16 kHz mono")
	}
	const piece = micRate * 2 / 10
	var speech time.Duration
	for p := pcm; len(p) >= piece; p = p[piece:] {
		if loudness(p[:piece]) > doubtQuiet {
			speech += 100 * time.Millisecond
		}
	}
	if speech < sampleLeast {
		return fmt.Errorf("only %.0f s of speech in it: read a little longer, or closer to the microphone", speech.Seconds())
	}
	if paths.StateDir() == "" {
		return errors.New("there is no home folder to keep it in")
	}
	to := samplePath()
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(to), ".live-voice-*") // only the user can read it
	if err != nil {
		return err
	}
	_, err = f.Write(makeWAV(micFormat(), pcm))
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), to)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Sample is the user's voice as kept, or nil if there is none.
func Sample() ([]byte, error) {
	wav, err := os.ReadFile(samplePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, pcm, err := readWAV(wav)
	return pcm, err
}

// ForgetSample deletes the user's voice. had is whether there was one.
func ForgetSample() (had bool, err error) {
	err = os.Remove(samplePath())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
