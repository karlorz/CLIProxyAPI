package helps

import (
	"context"
	"errors"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestStopTranslatedClaudeStreamCanceledBufferedTerminal(t *testing.T) {
	for _, capacity := range []int{1, 2} {
		for range 100 {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			out := make(chan cliproxyexecutor.StreamChunk, capacity)
			for range capacity {
				out <- cliproxyexecutor.StreamChunk{Payload: []byte("pending usage")}
			}
			want := errors.New("confirmed upstream failure")
			retained := want
			if !StopTranslatedClaudeStream(ctx, &retained, nil, nil, out) {
				t.Fatal("retained error was ignored")
			}
			if retained != nil || StopTranslatedClaudeStream(ctx, &retained, nil, nil, out) {
				t.Fatal("terminal error was retained for duplicate delivery")
			}
			close(out)
			terminals := 0
			for chunk := range out {
				if chunk.Err != nil {
					if chunk.Err != want {
						t.Fatalf("terminal error = %v, want %v", chunk.Err, want)
					}
					terminals++
				}
			}
			if terminals != 1 {
				t.Fatalf("terminal errors = %d, want 1 (capacity %d)", terminals, capacity)
			}
		}
	}
}

func TestStopTranslatedClaudeStreamCanceledEmptyBuffer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := make(chan cliproxyexecutor.StreamChunk, 1)
	want := errors.New("confirmed upstream failure")
	retained := want
	StopTranslatedClaudeStream(ctx, &retained, nil, nil, out)
	if chunk := <-out; chunk.Err != want {
		t.Fatalf("terminal error = %v, want %v", chunk.Err, want)
	}
}

func TestStopTranslatedClaudeStreamActivePreservesPayloadOrder(t *testing.T) {
	out := make(chan cliproxyexecutor.StreamChunk, 1)
	out <- cliproxyexecutor.StreamChunk{Payload: []byte("pending usage")}
	want := errors.New("confirmed upstream failure")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		retained := want
		StopTranslatedClaudeStream(ctx, &retained, nil, nil, out)
		close(out)
	}()
	select {
	case chunk := <-out:
		if string(chunk.Payload) != "pending usage" || chunk.Err != nil {
			t.Fatalf("first chunk = %#v, want pending usage", chunk)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("payload delivery blocked")
	}
	select {
	case chunk := <-out:
		if chunk.Err != want {
			t.Fatalf("terminal error = %v, want %v", chunk.Err, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("terminal delivery blocked")
	}
	<-done
}

func TestStopTranslatedClaudeStreamCanceledUnbufferedReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	retained := errors.New("confirmed upstream failure")
	out := make(chan cliproxyexecutor.StreamChunk)
	if !StopTranslatedClaudeStream(ctx, &retained, nil, nil, out) || retained != nil {
		t.Fatal("unbuffered canceled stream did not terminate")
	}
}

func TestStopTranslatedClaudeStreamCanceledKeepsQueuedError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := make(chan cliproxyexecutor.StreamChunk, 1)
	first := errors.New("first upstream failure")
	out <- cliproxyexecutor.StreamChunk{Err: first}
	retained := errors.New("later translated failure")
	StopTranslatedClaudeStream(ctx, &retained, nil, nil, out)
	if chunk := <-out; chunk.Err != first {
		t.Fatalf("queued error = %v, want first error %v", chunk.Err, first)
	}
}

func TestStopTranslatedClaudeStreamCanceledConcurrentDrain(t *testing.T) {
	for range 100 {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out := make(chan cliproxyexecutor.StreamChunk, 1)
		out <- cliproxyexecutor.StreamChunk{Payload: []byte("pending payload")}
		want := errors.New("confirmed upstream failure")
		start := make(chan struct{})
		received := make(chan int, 1)
		go func() {
			<-start
			terminals := 0
			for chunk := range out {
				if chunk.Err == want {
					terminals++
				}
			}
			received <- terminals
		}()
		close(start)
		retained := want
		StopTranslatedClaudeStream(ctx, &retained, nil, nil, out)
		close(out)
		select {
		case terminals := <-received:
			if terminals != 1 {
				t.Fatalf("terminal errors = %d, want 1", terminals)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent drain did not finish")
		}
	}
}
