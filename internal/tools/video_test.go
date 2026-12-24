package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFramePlan(t *testing.T) {
	for _, tc := range []struct {
		seconds float64
		n       int
		rate    float64
		pixels  int
	}{
		{0.5, 4, 8, 1 << 21},
		{12, 24, 2, 3 << 23 / 24},
		{64, 128, 2, 3 << 23 / 128},
		{600, 128, 0.213, 3 << 23 / 128},
	} {
		if n, rate, pixels := framePlan(tc.seconds); n != tc.n || rate != tc.rate || pixels != tc.pixels {
			t.Errorf("framePlan(%v) = %d, %v, %d; want %d, %v, %d", tc.seconds, n, rate, pixels, tc.n, tc.rate, tc.pixels)
		}
	}
	if n, rate, _ := framePlan(0); n < 2 || rate <= 0 || rate > 30 {
		t.Errorf("framePlan(0) = %d, %v", n, rate)
	}
}

func TestSplitJPEGs(t *testing.T) {
	a, b := []byte("\xff\xd8a\xff\xd9"), []byte("\xff\xd8bb\xff\xd9")
	if got := splitJPEGs(append(append([]byte{}, a...), b...)); !reflect.DeepEqual(got, [][]byte{a, b}) {
		t.Errorf("got %q", got)
	}
	if got := splitJPEGs(nil); got != nil {
		t.Errorf("of nothing: %q", got)
	}
}

func TestVideoPathsIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my clip.MP4")
	os.WriteFile(path, nil, 0o644)
	if got := VideoPathsIn("what happens in '" + path + "', and in gone.mp4 or main.ts?"); !reflect.DeepEqual(got, []string{path}) {
		t.Errorf("got %q", got)
	}
}

// TestAPathWrittenTwoWaysIsOne: or the clip would go, and cost, twice.
func TestAPathWrittenTwoWaysIsOne(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("a.mp4", nil, 0o644)
	if got := VideoPathsIn("look at a.mp4 (./a.mp4)"); !reflect.DeepEqual(got, []string{"a.mp4"}) {
		t.Errorf("got %q", got)
	}
}

// TestLoadVideoWithoutFFmpeg: the reason names what to install.
func TestLoadVideoWithoutFFmpeg(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mp4")
	os.WriteFile(path, nil, 0o644)
	t.Setenv("PATH", t.TempDir())
	if _, _, err := LoadVideo(context.Background(), path); err == nil || !strings.Contains(err.Error(), "needs ffmpeg") {
		t.Errorf("err = %v", err)
	}
}

// makeVideo has ffmpeg write one from its own arguments, or skips the test where there is no ffmpeg.
func makeVideo(t *testing.T, name string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	path := filepath.Join(t.TempDir(), name)
	if out, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, args...), path)...).CombinedOutput(); err != nil {
		t.Skipf("this ffmpeg can't make the test's video: %v: %s", err, out)
	}
	return path
}

// TestLoadVideo: the frames come in order, at the rate they say, no larger than they were.
func TestLoadVideo(t *testing.T) {
	path := makeVideo(t, "a.mkv", "-f", "lavfi", "-i", "color=red:s=320x180:d=3", "-f", "lavfi", "-i", "color=blue:s=320x180:d=3",
		"-filter_complex", "[0][1]concat=n=2", "-c:v", "mjpeg")
	block, info, err := LoadVideo(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if block.Type != "video" || block.Video.FPS != 2 || len(block.Video.Frames) != 12 || info.Frames != 12 || info.Tokens != 12*320*180/2048 {
		t.Fatalf("%d frames, %+v", len(block.Video.Frames), info)
	}
	for i, f := range block.Video.Frames {
		raw, _ := base64.StdEncoding.DecodeString(f)
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		c := color.RGBAModel.Convert(img.At(160, 90)).(color.RGBA)
		if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 180 || (c.R > c.B) != (i < 6) {
			t.Errorf("frame %d: %v %v", i, b, c)
		}
	}
}

// TestLoadVideoOfOnePicture: a clip is two frames at least.
func TestLoadVideoOfOnePicture(t *testing.T) {
	path := makeVideo(t, "a.mkv", "-f", "lavfi", "-i", "color=red:s=64x64:r=25", "-frames:v", "1", "-c:v", "mjpeg")
	if block, _, err := LoadVideo(context.Background(), path); err != nil || len(block.Video.Frames) < 2 {
		t.Errorf("%+v, %v", block.Video, err)
	}
}

// TestLoadVideoRefuses: a clip too long, a file that isn't one, and a playlist that calls itself one.
func TestLoadVideoRefuses(t *testing.T) {
	long := makeVideo(t, "long.mkv", "-f", "lavfi", "-i", "color=red:s=16x16:r=1:d=660", "-c:v", "mjpeg")
	junk := filepath.Join(t.TempDir(), "junk.mp4")
	os.WriteFile(junk, []byte("not a video"), 0o644)
	list := filepath.Join(t.TempDir(), "list.mp4")
	os.WriteFile(list, []byte("#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXTINF:3,\n"+long+"\n#EXT-X-ENDLIST\n"), 0o644)
	for path, want := range map[string]string{long: "11 minutes long", junk: "ffprobe", list: "ffprobe"} {
		if _, _, err := LoadVideo(context.Background(), path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", filepath.Base(path), err, want)
		}
	}
}
