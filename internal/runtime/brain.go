package runtime

import (
	"context"

	"github.com/alixanderthegreat/gordi/internal/brain"
)

// Brain is /brain (greatproject #1645): the library's notes and the journal's use, as the curator's
// view. No model is called.
func (loop *ConversationLoop) Brain(ctx context.Context) (string, error) {
	if loop.Searcher == nil {
		return "", errNoLibrary
	}
	notes, err := loop.Searcher.Notes(ctx)
	if err != nil {
		return "", err
	}
	now := loop.clock()
	use, err := loop.Journal.Usage(now.Add(-brain.Window))
	if err != nil {
		return "", err
	}
	return brain.Build(use, notes, now).Text(), nil
}
