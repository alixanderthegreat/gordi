package telemetry

import "testing"

// Telemetry is opt-in: with no telemetry_url, nothing is ever sent.
func TestOffWithoutURL(t *testing.T) {
	if New("") != nil {
		t.Error("a sender with no URL")
	}
	t.Setenv("GORDI_TELEMETRY", "off")
	if New("http://localhost:8080") != nil {
		t.Error("GORDI_TELEMETRY=off still sends")
	}
}
