package acpexec

import (
	"bufio"
	"context"
	"io"
	"testing"
	"testing/synctest"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// crashingWire connects to an agent that answers any request with two updates,
// half a line and the end of its output.
func crashingWire(update func(*wire)) *wire {
	input, requests := io.Pipe()
	output, replies := io.Pipe()
	go func() {
		_, _ = bufio.NewReader(input).ReadString('\n')
		for range 2 {
			_, _ = io.WriteString(replies, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}`+"\n")
		}
		_, _ = io.WriteString(replies, `{"jsonrpc":"2.0","met`)
		_ = replies.Close()
	}()
	var w *wire
	w = newWire(callbacks{handlers: Handlers{Update: func(context.Context, acp.SessionNotification) error {
		update(w)
		return nil
	}}}, requests, output, sdkLogger("agent", func() bool { return false }))
	return w
}

func promptCrashing(ctx context.Context, t *testing.T, w *wire) {
	t.Helper()
	if _, err := w.Prompt(ctx, acp.PromptRequest{SessionId: "s", Prompt: []acp.ContentBlock{acp.TextBlock("hi")}}); err == nil {
		t.Error("a prompt the agent never answered succeeded")
	}
}

func TestPromptReturnsAfterTheLastUpdatesOfAnAgentThatExited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handled := 0
		w := crashingWire(func(w *wire) {
			<-w.Done()
			time.Sleep(time.Second)
			handled++
		})
		promptCrashing(t.Context(), t, w)
		if handled != 2 {
			t.Errorf("prompt returned after %d of 2 updates", handled)
		}
		time.Sleep(time.Minute) // let the connection finish
	})
}

func TestPromptDoesNotWaitForeverForAStuckUpdate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		stuck := func(*wire) { <-release }
		start := time.Now()
		promptCrashing(t.Context(), t, crashingWire(stuck))
		if waited := time.Since(start); waited != drainTimeout {
			t.Errorf("waited %s, want %s", waited, drainTimeout)
		}

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start = time.Now()
		promptCrashing(ctx, t, crashingWire(stuck))
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("waited %s after cancellation", waited)
		}
		close(release)
		time.Sleep(time.Minute) // let the connections finish
	})
}
