package openai

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// media.go: what images and videos a request carries. They stay in the conversation, and a server
// that caches prompts reads each once. Two things end that: a request can only be so big, and a
// server may refuse one, which would otherwise fail every request after it too.

// maxMediaBytes bounds the images and videos of one request, as sent. goin takes 64 MB in all.
const maxMediaBytes = 48 << 20

// olderMediaNote stands in for one that no longer fits.
const olderMediaNote = "[an image or video sent earlier in this conversation; it isn't sent again]"

func (p oaiPart) isMedia() bool { return p.Type == "image_url" || p.Type == "video" }

func (p oaiPart) mediaBytes() int {
	n := 0
	if p.ImageURL != nil {
		n = len(p.ImageURL.URL)
	}
	for _, f := range p.Video {
		n += len(f)
	}
	return n
}

// mediaKey tells one image or video from another.
func (p oaiPart) mediaKey() [sha256.Size]byte {
	h := sha256.New()
	if p.ImageURL != nil {
		h.Write([]byte(p.ImageURL.URL))
	}
	for _, f := range p.Video {
		h.Write([]byte(f))
	}
	return [sha256.Size]byte(h.Sum(nil))
}

// noteMedia is msgs with a note in place of each image or video that note gives one for. A message
// left with only text is plain content again. It goes from the newest to the oldest.
func noteMedia(msgs []oaiMessage, note func(oaiPart) string) []oaiMessage {
	out := make([]oaiMessage, len(msgs))
	copy(out, msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		parts := append([]oaiPart(nil), msgs[i].Parts...)
		changed, media := false, false
		for j := len(parts) - 1; j >= 0; j-- {
			if !parts[j].isMedia() {
				continue
			}
			if s := note(parts[j]); s != "" {
				parts[j], changed = oaiPart{Type: "text", Text: s}, true
			} else {
				media = true
			}
		}
		switch {
		case !changed:
		case media:
			out[i].Parts = parts
		default:
			var texts []string
			for _, p := range parts {
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
			out[i].Parts, out[i].Content = nil, strPtr(strings.Join(texts, "\n"))
		}
	}
	return out
}

// withinBytes is msgs with the newest images and videos that fit in most bytes, and always the
// newest one; the older ones go as a note.
func withinBytes(msgs []oaiMessage, most int) []oaiMessage {
	used, full := 0, false
	return noteMedia(msgs, func(p oaiPart) string {
		n := p.mediaBytes()
		if full = full || used > 0 && used+n > most; full {
			return olderMediaNote
		}
		used += n
		return ""
	})
}

// withoutRefused is msgs with a note in place of each image or video the server has refused.
func (c *Client) withoutRefused(msgs []oaiMessage) []oaiMessage {
	c.refusedMu.Lock()
	defer c.refusedMu.Unlock()
	if len(c.refused) == 0 {
		return msgs
	}
	return noteMedia(msgs, func(p oaiPart) string { return c.refused[p.mediaKey()] })
}

// aboutMedia finds the servers' words for an image or video in their refusals.
var aboutMedia = regexp.MustCompile(`(?i)video|image|picture|\bvision\b|multi-?modal`)

// refuse notes that the server wouldn't take a request because of an image or video in it, and
// reports whether there was one to blame: the newest, or the newest video if it speaks of video.
func (c *Client) refuse(msgs []oaiMessage, status int, reply string) bool {
	if status != http.StatusBadRequest && status != http.StatusUnsupportedMediaType && status != http.StatusUnprocessableEntity ||
		!aboutMedia.MatchString(reply) {
		return false
	}
	var newest, video *oaiPart
	noteMedia(msgs, func(p oaiPart) string {
		if newest == nil {
			newest = &p
		}
		if video == nil && p.Type == "video" {
			video = &p
		}
		return ""
	})
	if newest == nil {
		return false
	}
	blamed, kind := newest, "An image"
	if video != nil && strings.Contains(strings.ToLower(reply), "video") {
		blamed = video
	}
	if blamed.Type == "video" {
		kind = "A video"
	}
	if r := []rune(strings.TrimSpace(reply)); len(r) > 300 {
		reply = string(r[:300]) + "..."
	}
	c.refusedMu.Lock()
	defer c.refusedMu.Unlock()
	if c.refused == nil {
		c.refused = map[[sha256.Size]byte]string{}
	}
	c.refused[blamed.mediaKey()] = fmt.Sprintf("[%s was here, but the server refused it, so you can't see it: %s]", kind, strings.TrimSpace(reply))
	return true
}
