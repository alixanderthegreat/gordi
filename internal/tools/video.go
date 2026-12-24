package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// video.go: a video as a content block. The model takes a clip as pictures in order, with how many
// there are to a second, so ffmpeg cuts it into frames here. It is a program to install, not a
// library: without it, a video is refused with a sentence saying so.

const (
	// MaxVideoSeconds is the longest clip taken: past it, the frames are too far apart to tell much.
	MaxVideoSeconds = 600
	videoRate       = 2.0 // frames a second, for a clip short enough
	leastFrames     = 4
	mostFrames      = 128 // a longer clip has them further apart, not more of them
	// Qwen's bounds, which goin keeps: the pixels of all a clip's frames together, and of one.
	videoPixels = 3 << 23
	framePixels = 1 << 21
	// A token is 32x32 pixels of two frames.
	pixelsPerVideoToken = 2 * 32 * 32
	videoTimeout        = 2 * time.Minute
	// videoFormats are the containers ffmpeg may open. Without the list, a playlist named .mp4 could
	// have it read other files.
	videoFormats = "mov,matroska,webm,avi"
)

var videoTypes = map[string]bool{".mp4": true, ".m4v": true, ".mov": true, ".webm": true, ".mkv": true, ".avi": true}

// IsVideo is whether path is a video's, by its extension.
func IsVideo(path string) bool { return videoTypes[strings.ToLower(filepath.Ext(path))] }

// VideoPathsIn finds paths to video files that exist in text, as ImagePathsIn does for images.
func VideoPathsIn(text string) []string { return pathsIn(text, IsVideo) }

// VideoInfo is what became of a clip.
type VideoInfo struct {
	Seconds       float64
	Frames, Bytes int
	Tokens        int // about what it costs in the prompt
}

// LoadVideo cuts the video at path into frames and gives them as one content block.
func LoadVideo(ctx context.Context, path string) (api.ContentBlock, VideoInfo, error) {
	var none api.ContentBlock
	if !IsVideo(path) {
		return none, VideoInfo{}, fmt.Errorf("%s is not a video gordi reads (mp4, m4v, mov, webm, mkv, avi)", path)
	}
	if _, err := os.Stat(path); err != nil {
		return none, VideoInfo{}, err
	}
	for _, program := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(program); err != nil {
			return none, VideoInfo{}, fmt.Errorf("a video needs %s to cut it into frames, and it isn't installed", program)
		}
	}
	full, err := filepath.Abs(path)
	if err != nil {
		return none, VideoInfo{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, videoTimeout)
	defer cancel()

	seconds, err := videoSeconds(ctx, full)
	if err != nil {
		return none, VideoInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	if seconds > MaxVideoSeconds {
		return none, VideoInfo{}, fmt.Errorf("%s is %.0f minutes long, over the %d a clip may be: cut out the part that matters (ffmpeg -ss START -t SECONDS -i FILE OUT)",
			path, seconds/60, MaxVideoSeconds/60)
	}
	n, rate, pixels := framePlan(seconds)
	frames, err := cutFrames(ctx, full, n, rate, pixels)
	if err != nil {
		return none, VideoInfo{}, fmt.Errorf("%s: %w", path, err)
	}
	size, err := jpeg.DecodeConfig(bytes.NewReader(frames[0]))
	if err != nil {
		return none, VideoInfo{}, fmt.Errorf("%s: its first frame: %w", path, err)
	}
	info := VideoInfo{Seconds: seconds, Frames: len(frames), Tokens: len(frames) * size.Width * size.Height / pixelsPerVideoToken}
	v := &api.VideoSource{MediaType: "image/jpeg", FPS: rate, Tokens: info.Tokens}
	for _, f := range frames {
		info.Bytes += len(f)
		v.Frames = append(v.Frames, base64.StdEncoding.EncodeToString(f))
	}
	return api.ContentBlock{Type: "video", Video: v}, info, nil
}

// framePlan is how many frames to take of a clip so long, how many to a second, and the most pixels
// each may have.
func framePlan(seconds float64) (n int, rate float64, pixels int) {
	rate = videoRate
	switch {
	case seconds*rate > mostFrames:
		rate = mostFrames / seconds
	case seconds*rate < leastFrames:
		rate = min(leastFrames/max(seconds, 0.01), 30)
	}
	rate = math.Round(rate*1000) / 1000
	n = min(max(int(math.Ceil(seconds*rate)), 2), mostFrames)
	return n, rate, min(videoPixels/n, framePixels)
}

// videoSeconds is how long the video is. A recorder that was stopped short, or a browser's, may not
// have written it down: then it is when the last picture shows.
func videoSeconds(ctx context.Context, path string) (float64, error) {
	probe := func(entries string) (string, error) {
		return runVideo(ctx, "ffprobe", "-v", "error", "-format_whitelist", videoFormats, "-select_streams", "v:0",
			"-show_entries", entries, "-of", "csv=p=0", "file:"+path)
	}
	out, err := probe("format=duration")
	if err != nil {
		return 0, err
	}
	if s, err := strconv.ParseFloat(strings.TrimSpace(out), 64); err == nil && s > 0 {
		return s, nil
	}
	if out, err = probe("packet=pts_time"); err != nil {
		return 0, err
	}
	last := -1.0
	for _, line := range strings.Fields(out) {
		if s, err := strconv.ParseFloat(strings.Trim(line, ","), 64); err == nil {
			last = max(last, s)
		}
	}
	if last < 0 {
		return 0, errors.New("there is no picture in it")
	}
	return last, nil
}

// cutFrames gives up to n frames of the video as JPEGs, rate to a second, none of more than so many pixels.
func cutFrames(ctx context.Context, path string, n int, rate float64, pixels int) ([][]byte, error) {
	by := fmt.Sprintf("min(1,sqrt(%d/(iw*ih)))", pixels)
	filter := fmt.Sprintf("fps=%g,scale=w='max(2,trunc(iw*%s/2)*2)':h='max(2,trunc(ih*%s/2)*2)'", rate, by, by)
	out, err := runVideo(ctx, "ffmpeg", "-v", "error", "-nostdin", "-format_whitelist", videoFormats, "-i", "file:"+path,
		"-map", "0:v:0", "-vf", filter, "-frames:v", strconv.Itoa(n), "-c:v", "mjpeg", "-pix_fmt", "yuvj420p", "-q:v", "3", "-f", "image2pipe", "pipe:1")
	if err != nil {
		return nil, err
	}
	frames := splitJPEGs([]byte(out))
	switch len(frames) {
	case 0:
		return nil, errors.New("there is no picture in it")
	case 1:
		frames = append(frames, frames[0]) // a clip is two frames at least
	}
	return frames, nil
}

// splitJPEGs cuts apart JPEGs that follow each other: where one's end mark meets the next's start.
func splitJPEGs(b []byte) [][]byte {
	var all [][]byte
	for len(b) > 0 {
		i := bytes.Index(b, []byte{0xff, 0xd9, 0xff, 0xd8})
		if i < 0 {
			return append(all, b)
		}
		all = append(all, b[:i+2])
		b = b[i+2:]
	}
	return all
}

// runVideo runs one of ffmpeg's programs and gives what it wrote, or the last thing it complained of.
func runVideo(ctx context.Context, program string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	var out, complaint bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &complaint
	err := cmd.Run()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("%s took over %s", program, videoTimeout)
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		lines := strings.Split(strings.TrimSpace(complaint.String()), "\n")
		return "", fmt.Errorf("%s: %w: %s", program, err, lines[len(lines)-1])
	}
	return out.String(), nil
}
