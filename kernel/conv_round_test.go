package kernel

import (
	"testing"
	"time"
)

func TestEachRoundsEndIsKeptForItsConversation(t *testing.T) {
	before := time.Now()
	NoteRoundText("21f8be9f-1aaa-48d2", "", 3, false)
	at := convRoundEndedAt("21f8be9f-1aaa-48d2")
	if at.Before(before) || time.Since(at) > time.Second {
		t.Fatalf("a round with no text, ended at %v", at)
	}
	if !convRoundEndedAt("not-a-conversation").IsZero() {
		t.Fatal("a conversation with no round")
	}
}
