package notify

import (
	"context"
	"strings"
	"testing"
)

// The address holds the bot token, and errors are logged and shown.
func TestErrorsLeaveOutTheAddress(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := Send(ctx, "https://api.telegram.org/bot123:abc/sendMessage?chat_id=1", Message{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "abc") {
		t.Fatal(err)
	}
	if Permanent(err) || !Permanent(&StatusError{"ntfy", 404, ""}) || Permanent(&StatusError{"ntfy", 429, ""}) {
		t.Fatal("wrong errors are retried")
	}
}
