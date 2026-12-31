package voice

import (
	"errors"
	"io"
)

// devices are the microphone and the speakers as streams, for a live conversation.
type devices struct {
	mic     io.Reader
	speaker io.Writer
	close   func()
}

func openDevices() (*devices, error) {
	return nil, errors.New("a live conversation doesn't work on Windows yet; Ctrl+R does")
}
