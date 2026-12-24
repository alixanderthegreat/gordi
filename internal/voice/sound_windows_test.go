package voice

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Silence, so nobody hears the tests.
func silence(t *testing.T, d time.Duration) string {
	path := filepath.Join(t.TempDir(), "silence.wav")
	if err := os.WriteFile(path, makeWAV(micFormat(), make([]byte, int(d.Seconds()*micRate)*2)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlay(t *testing.T) {
	p, err := findPlayer()
	if err != nil {
		t.Skip(err)
	}
	short, long := silence(t, 600*time.Millisecond), silence(t, 20*time.Second)
	start := time.Now()
	if err := p.play(context.Background(), short); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 500*time.Millisecond || took > 3*time.Second {
		t.Errorf("0.6 s took %v", took)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start = time.Now()
	if err := p.play(ctx, long); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("stopped after %v, %v", time.Since(start), err)
	}
}

// What the mic hears is only measured, then thrown away.
func TestRecord(t *testing.T) {
	if _, _, err := Check(); err != nil {
		t.Skip(err)
	}
	t.Setenv("TEMP", t.TempDir())
	t.Setenv("TMP", os.Getenv("TEMP"))
	for range 2 { // the mic is free again for the second
		rec, err := StartRecording()
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond) // longer than all the buffers together
		path, err := rec.Stop()
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		os.Remove(path)
		if err != nil {
			t.Fatal(err)
		}
		_, samples, err := readWAV(b)
		if got := float64(len(samples)) / 2 / micRate; err != nil || got < 1.2 || got > 1.8 {
			t.Errorf("1.5 s gave %.2f s, %v", got, err)
		}
	}
	rec, err := StartRecording()
	if err != nil {
		t.Fatal(err)
	}
	rec.Cancel()
	if left, _ := os.ReadDir(os.Getenv("TEMP")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
