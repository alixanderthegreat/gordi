package runtime

import (
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// Compacting rewrites the history, so the request after it reads the whole (now short) conversation
// cold. When that request would be cold anyway, the compaction costs nothing extra, and every turn
// after it re-reads a summary instead of the long history (greatproject #1318).
//
// The cold moment gordi can see coming is time: the model server keeps a conversation in its cache,
// and in host RAM after another caller takes the slot, but not forever. On goinfer serve (2026-12-03/04,
// gordi's calls over 4k tokens): after gaps of 15-60 minutes 2 of 2 came back warm, restored from host
// RAM; after gaps over an hour (overnight, with the condense job and the worker on the model) 2 of 2
// came back cold. Cold calls after short gaps (4 of 64) have no sign beforehand.
const (
	// earlyCompactShare: past this share of the compaction threshold, a turn that starts cold
	// compacts first. Below it the history is short enough to keep whole.
	earlyCompactShare = 0.5

	// coldAfter: a conversation whose last reply is this old is taken to have left the server's cache.
	coldAfter = time.Hour
)

// startsCold reports whether a turn starting at now will read its history cold: its last reply (lastReply,
// or the session's last update after a resume, when this process hasn't sent anything yet) is coldAfter
// old or more. A session with no reply yet has nothing to read back.
func startsCold(lastReply, sessionUpdated, now time.Time) bool {
	last := lastReply
	if last.IsZero() {
		last = sessionUpdated
	}
	return !last.IsZero() && now.Sub(last) >= coldAfter
}

// ShouldCompactEarly reports whether a turn that startsCold should compact before its first request: the
// history (the server's last count or the estimate, whichever is larger, as ShouldCompact counts it) is
// past earlyCompactShare of the threshold. At the threshold itself ShouldCompact already compacts.
func ShouldCompactEarly(inputTokens int, messages []api.Message, cfg *Config, cold bool) bool {
	if !cfg.CompactionEnabled || !cold {
		return false
	}
	n, t := max(inputTokens, EstimateTokens(messages)), compactionThreshold(cfg)
	return n >= int(float64(t)*earlyCompactShare) && n < t
}
