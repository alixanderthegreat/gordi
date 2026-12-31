//go:build !windows

package voice

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
)

// devices are the microphone and the speakers as streams of 16-bit mono samples, for a live conversation.
type devices struct {
	mic     io.Reader // liveMicRate samples a second
	speaker io.Writer // liveSpeakRate
	close   func()
}

// Programs that stream sound, in the order tried: PipeWire's own, then ALSA's. Each ends by itself when Gordi is gone.
var streamers = []struct {
	record, play string
	args         func(rate int) []string
}{
	{"pw-record", "pw-play", func(rate int) []string {
		return []string{"--raw", "--format", "s16", "--channels", "1", "--rate", strconv.Itoa(rate), "--latency", "20ms", "-"}
	}},
	{"arecord", "aplay", func(rate int) []string {
		return []string{"-q", "-t", "raw", "-f", "S16_LE", "-c", "1", "-r", strconv.Itoa(rate), "--buffer-time=100000", "-"}
	}},
}

func openDevices() (*devices, error) {
	for _, s := range streamers {
		record, err := exec.LookPath(s.record)
		if err != nil {
			continue
		}
		play, err := exec.LookPath(s.play)
		if err != nil {
			continue
		}
		speaker, stopSpeaker, err := pipeTo(exec.Command(play, s.args(liveSpeakRate)...), true)
		if err != nil {
			return nil, fmt.Errorf("start %s: %w", s.play, err)
		}
		mic, stopMic, err := pipeTo(exec.Command(record, s.args(liveMicRate)...), false)
		if err != nil {
			stopSpeaker()
			return nil, fmt.Errorf("start %s: %w", s.record, err)
		}
		return &devices{mic: mic, speaker: speaker, close: func() { stopMic(); stopSpeaker() }}, nil
	}
	return nil, errors.New("a live conversation needs pw-record and pw-play (PipeWire), or arecord and aplay (alsa-utils)")
}

// pipeTo starts cmd and gives what it writes or, with feed, what it reads from. stop ends it.
func pipeTo(cmd *exec.Cmd, feed bool) (ours *os.File, stop func(), err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	ours, theirs := r, w
	if feed {
		ours, theirs = w, r
		cmd.Stdin = theirs
	} else {
		cmd.Stdout = theirs
	}
	err = cmd.Start()
	theirs.Close()
	if err != nil {
		ours.Close()
		return nil, nil, err
	}
	return ours, func() {
		cmd.Process.Kill() //nolint:errcheck // it may be gone already
		ours.Close()
		cmd.Wait() //nolint:errcheck // killed
	}, nil
}
