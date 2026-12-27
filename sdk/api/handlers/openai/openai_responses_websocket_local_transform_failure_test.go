package openai

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

type localTransformCloseResult struct {
	wrote bool
	err   error
}

func TestIsLocalRequiredTransformFailureMessageOnlyMarker(t *testing.T) {
	if isLocalRequiredTransformFailureMessage(nil) {
		t.Fatal("nil errMsg matched local marker")
	}
	if isLocalRequiredTransformFailureMessage(&interfaces.ErrorMessage{StatusCode: http.StatusBadGateway, Error: errors.New(handlers.LocalRequiredTransformFailurePublicMessage)}) {
		t.Fatal("unmarked 502 with same message text matched local marker")
	}
	if isLocalRequiredTransformFailureMessage(&interfaces.ErrorMessage{StatusCode: http.StatusBadGateway, Error: errors.New("upstream bad gateway")}) {
		t.Fatal("generic 502 matched local marker")
	}
	marked := &interfaces.ErrorMessage{
		StatusCode: http.StatusBadGateway,
		Error:      handlers.NewLocalRequiredTransformFailureError(errors.New("internal cause")),
	}
	if !isLocalRequiredTransformFailureMessage(marked) {
		t.Fatal("marked local failure message did not match local marker")
	}
}

func TestCloseForLocalRequiredTransformFailureDeliversPayloadThenCloseOnce(t *testing.T) {
	type serverOutcome struct {
		first  localTransformCloseResult
		second localTransformCloseResult
	}
	serverDone := make(chan serverOutcome, 1)
	serverErrCh := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, errUpgrade := responsesWebsocketUpgrader.Upgrade(w, r, nil)
		if errUpgrade != nil {
			serverErrCh <- errUpgrade
			return
		}
		defer func() { _ = conn.Close() }()
		writer := newResponsesWebsocketWriter(conn)
		payload := []byte(`{"type":"error","status":502}`)
		w1, err1 := writer.closeForLocalRequiredTransformFailure(payload)
		w2, err2 := writer.closeForLocalRequiredTransformFailure(payload)
		serverDone <- serverOutcome{
			first:  localTransformCloseResult{wrote: w1, err: err1},
			second: localTransformCloseResult{wrote: w2, err: err2},
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, errDial := websocket.DefaultDialer.Dial(wsURL, nil)
	if errDial != nil {
		t.Fatalf("dial websocket: %v", errDial)
	}
	defer func() { _ = conn.Close() }()

	if errSet := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); errSet != nil {
		t.Fatalf("set read deadline: %v", errSet)
	}
	msgType, frame, errRead := conn.ReadMessage()
	if errRead != nil {
		t.Fatalf("read terminal payload: %v", errRead)
	}
	if msgType != websocket.TextMessage || string(frame) != `{"type":"error","status":502}` {
		t.Fatalf("unexpected terminal frame type=%d payload=%q", msgType, frame)
	}
	_, _, errCloseRead := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(errCloseRead, &closeErr) {
		t.Fatalf("expected close frame after payload, got %v", errCloseRead)
	}
	if closeErr.Code != websocket.CloseInternalServerErr {
		t.Fatalf("close code = %d, want %d (CloseInternalServerErr)", closeErr.Code, websocket.CloseInternalServerErr)
	}

	select {
	case out := <-serverDone:
		if !out.first.wrote || out.first.err != nil {
			t.Fatalf("first closeForLocalRequiredTransformFailure = (wrote=%v, err=%v), want (true, nil)", out.first.wrote, out.first.err)
		}
		if out.second.wrote || out.second.err != nil {
			t.Fatalf("second closeForLocalRequiredTransformFailure = (wrote=%v, err=%v), want (false, nil) via closing CAS", out.second.wrote, out.second.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server close result")
	}
	select {
	case errServer := <-serverErrCh:
		t.Fatalf("server upgrade error: %v", errServer)
	default:
	}
}

func TestCloseForLocalRequiredTransformFailureLockContentionBoundedAndHonestNonDelivery(t *testing.T) {
	serverDone := make(chan localTransformCloseResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, errUpgrade := responsesWebsocketUpgrader.Upgrade(w, r, nil)
		if errUpgrade != nil {
			serverDone <- localTransformCloseResult{err: errUpgrade}
			return
		}
		defer func() { _ = conn.Close() }()
		writer := newResponsesWebsocketWriter(conn)
		// Shrink bound via test field override to keep test fast without wall-clock time.Sleep.
		writer.localTransformTerminalBound = 50 * time.Millisecond
		writer.writeMu.Lock()
		var unlockOnce sync.Once
		unlock := func() { unlockOnce.Do(func() { writer.writeMu.Unlock() }) }
		defer unlock()

		closeResultCh := make(chan localTransformCloseResult, 1)
		go func() {
			wrote, errClose := writer.closeForLocalRequiredTransformFailure([]byte(`{"type":"error"}`))
			closeResultCh <- localTransformCloseResult{wrote: wrote, err: errClose}
		}()

		select {
		case res := <-closeResultCh:
			unlock()
			serverDone <- res
		case <-time.After(2 * time.Second):
			serverDone <- localTransformCloseResult{err: errors.New("bounded close did not return while writeMu was held")}
			return
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, errDial := websocket.DefaultDialer.Dial(wsURL, nil)
	if errDial != nil {
		t.Fatalf("dial websocket: %v", errDial)
	}
	defer func() { _ = conn.Close() }()

	if errSet := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); errSet != nil {
		t.Fatalf("set read deadline: %v", errSet)
	}
	_, frame, errRead := conn.ReadMessage()
	if errRead == nil {
		t.Fatalf("client received unexpected frame while lock held: %q", frame)
	}

	select {
	case res := <-serverDone:
		if res.err != nil {
			t.Fatalf("server close helper returned error: %v", res.err)
		}
		if res.wrote {
			t.Fatal("expected wrote=false (honest non-delivery) on lock-budget timeout")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not report bounded lock close result")
	}
}

func TestForwardResponsesWebsocketLocalRequiredTransformFailureExplicitSanitizedTerminal(t *testing.T) {
	base := handlers.NewBaseAPIHandlers(&config.SDKConfig{}, nil)
	h := NewOpenAIResponsesAPIHandler(base)

	const rawSecret = "RAW_INTERNAL_CAUSE_DETAIL_MUST_NOT_LEAK_AB12CD"
	serverDone := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, errUpgrade := responsesWebsocketUpgrader.Upgrade(w, r, nil)
		if errUpgrade != nil {
			serverDone <- errUpgrade
			return
		}
		defer func() { _ = conn.Close() }()

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = r
		writer := newResponsesWebsocketWriter(conn)

		suppressCalled := make(chan struct{}, 1)
		cancelCalled := make(chan struct{}, 1)
		errCh := make(chan *interfaces.ErrorMessage, 1)
		// dataCh is open and empty and localInterrupt is nil, so select takes buffered errs deterministically.
		dataCh := make(chan []byte)
		errCh <- &interfaces.ErrorMessage{
			StatusCode: http.StatusBadGateway,
			Error:      handlers.NewLocalRequiredTransformFailureError(errors.New(rawSecret)),
		}

		_, _, _, errRet, errForward := h.forwardResponsesWebsocket(
			ctx,
			writer,
			func(params ...interface{}) {
				select {
				case cancelCalled <- struct{}{}:
				default:
				}
			},
			dataCh,
			errCh,
			newInMemoryWebsocketTimelineLog(),
			"sess-local-transform",
			responsesWebsocketForwardOptions{
				suppressError: func(msg *interfaces.ErrorMessage) bool {
					select {
					case suppressCalled <- struct{}{}:
					default:
					}
					return true
				},
			},
		)
		if errRet == nil {
			serverDone <- errors.New("forwardResponsesWebsocket returned nil forwardErrMsg for local required failure")
			return
		}
		if errForward == nil {
			serverDone <- errors.New("forwardResponsesWebsocket returned nil errForward (would allow replay/continue instead of exit)")
			return
		}
		select {
		case <-suppressCalled:
			serverDone <- errors.New("opts.suppressError was consulted before local required-transform branch")
			return
		default:
		}
		select {
		case <-cancelCalled:
		default:
			serverDone <- errors.New("cancel was not called for local required-transform failure")
			return
		}
		serverDone <- nil
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, errDial := websocket.DefaultDialer.Dial(wsURL, nil)
	if errDial != nil {
		t.Fatalf("dial websocket: %v", errDial)
	}
	defer func() { _ = conn.Close() }()

	if errSet := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); errSet != nil {
		t.Fatalf("set read deadline: %v", errSet)
	}
	msgType, payload, errRead := conn.ReadMessage()
	if errRead != nil {
		t.Fatalf("expected explicit local terminal payload before close, got read error: %v", errRead)
	}
	if msgType != websocket.TextMessage {
		t.Fatalf("terminal message type = %d, want TextMessage", msgType)
	}
	if strings.Contains(string(payload), rawSecret) {
		t.Fatalf("terminal payload leaked internal cause text: %s", payload)
	}
	if !strings.Contains(string(payload), handlers.LocalRequiredTransformFailurePublicMessage) {
		t.Fatalf("terminal payload missing static public failure message: %s", payload)
	}
	if !strings.Contains(string(payload), "502") {
		t.Fatalf("terminal payload missing status 502: %s", payload)
	}

	_, _, errAfter := conn.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(errAfter, &closeErr) {
		t.Fatalf("expected close frame after local terminal payload, got %v", errAfter)
	}
	if closeErr.Code != websocket.CloseInternalServerErr {
		t.Fatalf("close code = %d, want %d (CloseInternalServerErr)", closeErr.Code, websocket.CloseInternalServerErr)
	}

	select {
	case errServer := <-serverDone:
		if errServer != nil {
			t.Fatalf("server forward assertion failed: %v", errServer)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server forward result")
	}
}
