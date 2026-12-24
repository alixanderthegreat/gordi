package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Sound through winmm, which every Windows has: it turns what is asked for into what the device has.
var (
	winmm = windows.NewLazySystemDLL("winmm.dll")

	waveInGetNumDevs       = winmm.NewProc("waveInGetNumDevs")
	waveInOpen             = winmm.NewProc("waveInOpen")
	waveInPrepareHeader    = winmm.NewProc("waveInPrepareHeader")
	waveInUnprepareHeader  = winmm.NewProc("waveInUnprepareHeader")
	waveInAddBuffer        = winmm.NewProc("waveInAddBuffer")
	waveInStart            = winmm.NewProc("waveInStart")
	waveInReset            = winmm.NewProc("waveInReset")
	waveInClose            = winmm.NewProc("waveInClose")
	waveOutGetNumDevs      = winmm.NewProc("waveOutGetNumDevs")
	waveOutOpen            = winmm.NewProc("waveOutOpen")
	waveOutPrepareHeader   = winmm.NewProc("waveOutPrepareHeader")
	waveOutUnprepareHeader = winmm.NewProc("waveOutUnprepareHeader")
	waveOutWrite           = winmm.NewProc("waveOutWrite")
	waveOutReset           = winmm.NewProc("waveOutReset")
	waveOutClose           = winmm.NewProc("waveOutClose")
	waveOutGetErrorText    = winmm.NewProc("waveOutGetErrorTextW") // the same texts for both
)

const (
	defaultDevice = 0xFFFFFFFF // WAVE_MAPPER
	bufferDone    = 1          // WHDR_DONE

	lookEvery    = 20 * time.Millisecond
	micBuffers   = 10
	micBufferLen = micRate * 2 / 10 // 0.1 s: ten of them outlast any delay in emptying them
)

// waveHeader is Windows' WAVEHDR: a buffer handed over to be filled or played.
type waveHeader struct {
	data          uintptr
	length, taken uint32
	user          uintptr
	flags, loops  uint32
	next, unused  uintptr
}

func (h *waveHeader) done() bool { return atomic.LoadUint32(&h.flags)&bufferDone != 0 }

// sound calls a winmm function; it gives 0 when all is well. What the arguments point to stays where it is
// meanwhile, as with LazyProc.Call.
//
//go:uintptrescapes
func sound(p *windows.LazyProc, args ...uintptr) error {
	code, _, _ := p.Call(args...)
	if code == 0 {
		return nil
	}
	var text [256]uint16
	waveOutGetErrorText.Call(code, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text))) //nolint:errcheck
	if s := windows.UTF16ToString(text[:]); s != "" {
		return errors.New(s)
	}
	return fmt.Errorf("Windows sound error %d", code)
}

// Recording is the mic being recorded.
type Recording struct {
	stop chan struct{}
	done chan struct{} // closed once pcm and err are there
	pcm  []byte
	err  error
}

// StartRecording starts recording the default mic.
func StartRecording() (*Recording, error) {
	if n, _, _ := waveInGetNumDevs.Call(); n == 0 {
		return nil, errors.New("Windows has no microphone")
	}
	r := &Recording{stop: make(chan struct{}), done: make(chan struct{})}
	started := make(chan error, 1)
	go func() {
		defer close(r.done)
		r.pcm, r.err = record(started, r.stop)
	}()
	if err := <-started; err != nil {
		return nil, fmt.Errorf("the microphone: %w", err)
	}
	return r, nil
}

// record keeps what the mic hears until stop closes. It says on started, once, whether it could begin.
func record(started chan<- error, stop <-chan struct{}) (pcm []byte, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	format := append(micFormat(), 0, 0)
	var mic uintptr
	if err := sound(waveInOpen, uintptr(unsafe.Pointer(&mic)), defaultDevice, uintptr(unsafe.Pointer(&format[0])), 0, 0, 0); err != nil {
		started <- err
		return nil, err
	}
	defer waveInClose.Call(mic) //nolint:errcheck

	// Windows writes in these until waveInReset, which the garbage collector doesn't know.
	var pin runtime.Pinner
	defer pin.Unpin()
	size := unsafe.Sizeof(waveHeader{})
	headers := make([]*waveHeader, micBuffers)
	buffers := make([][]byte, micBuffers)
	defer func() {
		waveInReset.Call(mic) //nolint:errcheck
		for _, h := range headers {
			if h != nil {
				waveInUnprepareHeader.Call(mic, uintptr(unsafe.Pointer(h)), size) //nolint:errcheck
			}
		}
	}()
	for i := range headers {
		buffers[i] = make([]byte, micBufferLen)
		h := &waveHeader{data: uintptr(unsafe.Pointer(&buffers[i][0])), length: micBufferLen}
		pin.Pin(&buffers[i][0])
		pin.Pin(h)
		if err = sound(waveInPrepareHeader, mic, uintptr(unsafe.Pointer(h)), size); err == nil {
			headers[i] = h
			err = sound(waveInAddBuffer, mic, uintptr(unsafe.Pointer(h)), size)
		}
		if err != nil {
			started <- err
			return nil, err
		}
	}
	if err := sound(waveInStart, mic); err != nil {
		started <- err
		return nil, err
	}
	started <- nil

	next := 0 // the buffers fill in turn
	for {
		select {
		case <-stop:
			waveInReset.Call(mic) //nolint:errcheck // gives back every buffer, with what is in it
			for range headers {
				if h := headers[next]; h.done() {
					pcm = append(pcm, buffers[next][:h.taken]...)
				}
				next = (next + 1) % micBuffers
			}
			return pcm, nil
		case <-time.After(lookEvery):
		}
		for headers[next].done() {
			h := headers[next]
			pcm = append(pcm, buffers[next][:h.taken]...)
			if err := sound(waveInAddBuffer, mic, uintptr(unsafe.Pointer(h)), size); err != nil {
				return pcm, err // such as a mic that was unplugged
			}
			next = (next + 1) % micBuffers
		}
	}
}

// Stop ends the recording and returns the WAV's path; the caller removes it.
func (r *Recording) Stop() (string, error) {
	close(r.stop)
	<-r.done
	switch {
	case r.err != nil:
		return "", fmt.Errorf("the microphone: %w", r.err)
	case len(r.pcm) == 0:
		return "", errors.New("nothing was recorded")
	case len(bytes.Trim(r.pcm, "\x00")) == 0: // a mic that works always has some noise
		return "", errors.New("the microphone gave only silence: it may be muted, or Windows' privacy settings may keep desktop apps from it")
	}
	return writeTemp(makeWAV(micFormat(), r.pcm))
}

// Cancel ends the recording and throws it away.
func (r *Recording) Cancel() {
	close(r.stop)
	<-r.done
}

func findPlayer() (player, error) {
	if n, _, _ := waveOutGetNumDevs.Call(); n == 0 {
		return player{}, errors.New("Windows has no speakers")
	}
	return player{"the default speakers", true, playWAV}, nil
}

// playWAV plays the WAV at path, until it is over or ctx ends.
func playWAV(ctx context.Context, path string) error {
	file, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	format, samples, err := readWAV(file)
	if err != nil {
		return err
	}
	frame := int(binary.LittleEndian.Uint16(format[12:]))
	if frame == 0 {
		return errors.New("a WAV that doesn't say its format")
	}
	samples = samples[:len(samples)/frame*frame]
	if len(samples) == 0 {
		return nil
	}
	if len(format) == 16 {
		format = append(bytes.Clone(format), 0, 0) // WAVEFORMATEX ends with the size of what follows
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var out uintptr
	if err := sound(waveOutOpen, uintptr(unsafe.Pointer(&out)), defaultDevice, uintptr(unsafe.Pointer(&format[0])), 0, 0, 0); err != nil {
		return err
	}
	defer waveOutClose.Call(out) //nolint:errcheck
	var pin runtime.Pinner       // Windows reads it until it is done
	defer pin.Unpin()
	h := &waveHeader{data: uintptr(unsafe.Pointer(&samples[0])), length: uint32(len(samples))}
	pin.Pin(&samples[0])
	pin.Pin(h)
	size := unsafe.Sizeof(*h)
	if err := sound(waveOutPrepareHeader, out, uintptr(unsafe.Pointer(h)), size); err != nil {
		return err
	}
	defer waveOutUnprepareHeader.Call(out, uintptr(unsafe.Pointer(h)), size) //nolint:errcheck
	defer waveOutReset.Call(out)                                             //nolint:errcheck // at once, when it isn't over
	if err := sound(waveOutWrite, out, uintptr(unsafe.Pointer(h)), size); err != nil {
		return err
	}
	// Speakers that were taken away never finish, so not much longer than it lasts.
	perSecond := max(1, int(binary.LittleEndian.Uint32(format[8:])))
	over := time.After(time.Duration(len(samples)/perSecond+5) * time.Second)
	for !h.done() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-over:
			return errors.New("the speakers stopped")
		case <-time.After(lookEvery):
		}
	}
	return nil
}

// Check reports what this machine would record and play with, or why voice can't work here. It neither records
// nor plays.
func Check() (recorder, playing string, err error) {
	if n, _, _ := waveInGetNumDevs.Call(); n == 0 {
		return "", "", errors.New("Windows has no microphone")
	}
	p, err := findPlayer()
	if err != nil {
		return "the default microphone", "", err
	}
	return "the default microphone", p.name, nil
}
