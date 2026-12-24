/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.bison9.com/agent/clock"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/gatewayproto"
	"go.bison9.com/agency/logger"
)

// speakCall is one SpeakReply call a fakeSpeaker saw.
type speakCall struct {
	agentID, sessionKey, text string
}

// fakeSpeaker stands in for the agent loop's speech: it returns audio (or
// err) at once, or, with hold set, once hold is closed or its context ends
// (which it reports on cancelled).
type fakeSpeaker struct {
	mu        sync.Mutex
	problem   string
	off       map[string]bool // agents with voice replies off
	audio     SpokenAudio
	err       error
	hold      chan struct{}
	cancelled chan struct{}
	calls     []speakCall
}

func newFakeSpeaker(audio SpokenAudio) *fakeSpeaker {
	return &fakeSpeaker{audio: audio, cancelled: make(chan struct{}, 8)}
}

func (f *fakeSpeaker) ReplyAudioProblem() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.problem
}

func (f *fakeSpeaker) VoiceRepliesOn(agentID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.off[agentID]
}

// setOff switches agentID's voice replies off (or back on).
func (f *fakeSpeaker) setOff(agentID string, off bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.off == nil {
		f.off = map[string]bool{}
	}
	f.off[agentID] = off
}

func (f *fakeSpeaker) setProblem(p string) {
	f.mu.Lock()
	f.problem = p
	f.mu.Unlock()
}

func (f *fakeSpeaker) SpeakReply(ctx context.Context, agentID, sessionKey, text string) (SpokenAudio, error) {
	f.mu.Lock()
	f.calls = append(f.calls, speakCall{agentID, sessionKey, text})
	hold, audio, err := f.hold, f.audio, f.err
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			f.cancelled <- struct{}{}
			return SpokenAudio{}, ctx.Err()
		}
	}
	return audio, err
}

func (f *fakeSpeaker) callList() []speakCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// audioTone is seconds of a 440 Hz tone as a TTS model returns it: mono
// 16-bit PCM at 24 kHz.
func audioTone(seconds float64) SpokenAudio {
	return SpokenAudio{PCM: tonePCM(24000, 440, 0.5, seconds), SampleRate: 24000, Channels: 1}
}

// testLeadSeconds is the buffer the tests' clients declare (capAudio);
// leadChunks is the number of chunks that go at once (the head start);
// chunkDuration is how long one full chunk plays for.
const testLeadSeconds = 2

var (
	capAudio      = replyAudioCap(testLeadSeconds)
	chunkDuration = audioDuration(audioChunkBytes)
	leadChunks    = chunksIn(testLeadSeconds)
)

// replyAudioCap is the connect cap declaring a buffer of seconds.
func replyAudioCap(seconds int) string {
	return gatewayproto.CapReplyAudio + "=" + strconv.Itoa(seconds)
}

// chunksIn is the number of full chunks in seconds of audio.
func chunksIn(seconds int) int {
	return int(time.Duration(seconds) * time.Second / chunkDuration)
}

// longChunks is the length in chunks of a long reply: its head start, then
// 8 chunks paced. longTone is that reply as a TTS model returns it.
var longChunks = leadChunks + 8

func longTone() SpokenAudio {
	return audioTone(float64(longChunks) * chunkDuration.Seconds())
}

// audioServer is a device server with voice replies (a speaker installed)
// on a fake clock, or plain (none) when speaker is nil.
type audioServer struct {
	srv     *Server
	wsURL   string
	speaker *fakeSpeaker
	clk     *clock.Fake
}

func newAudioServer(t *testing.T, speaker *fakeSpeaker, maxSeconds int) *audioServer {
	t.Helper()
	opts := ServerOptions{ServerVersion: "test-1", AutoApprove: true, ReplyAudio: ReplyAudioOptions{MaxSeconds: maxSeconds}}
	srv, _, wsURL := newTestServer(t, opts)
	if speaker != nil {
		srv.SetReplySpeaker(speaker)
	}
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	srv.clock = clk
	return &audioServer{srv: srv, wsURL: wsURL, speaker: speaker, clk: clk}
}

// connect opens a paired connection declaring caps and returns it with its
// hello-ok payload as JSON.
func (a *audioServer) connect(t *testing.T, caps ...string) (*emulator, *websocket.Conn, json.RawMessage) {
	t.Helper()
	em := newEmulator(t)
	em.caps = caps
	conn, resp := em.open(t, a.wsURL, "")
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("close: %v", err)
		}
	})
	if !resp.OK {
		t.Fatalf("connect refused: %+v", resp.Error)
	}
	return em, conn, resp.Payload
}

// send sends chat.send id with idempotencyKey run and reads its ack.
func (a *audioServer) send(t *testing.T, em *emulator, conn *websocket.Conn, id, run, message string) {
	t.Helper()
	em.writeReq(t, conn, id, "chat.send", map[string]any{"message": message, "idempotencyKey": run})
	f := readWire(t, conn)
	if f.Type != gatewayproto.FrameRes || f.ID != id || !f.OK {
		t.Fatalf("chat.send %s: got %s", id, f.raw)
	}
}

// reply delivers the agent's final reply to run.
func (a *audioServer) reply(t *testing.T, em *emulator, run, text string) {
	t.Helper()
	if err := a.srv.DeliverReply(context.Background(), "device:"+em.deviceID(), run, text, nil, bus.OutcomeOK); err != nil {
		t.Fatalf("DeliverReply %s: %v", run, err)
	}
}

// wireFrame is one frame as received: its bytes and its envelope.
type wireFrame struct {
	raw     []byte
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	OK      bool            `json:"ok"`
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
	Seq     *uint64         `json:"seq"`
}

// frameReader reads a connection's frames in the background, so a test can
// wait for one with a timeout: a read deadline that expires would break
// the websocket connection for every later read.
type frameReader struct {
	frames chan wireFrame
	err    chan error
}

var frameReaders sync.Map // *websocket.Conn -> *frameReader

func readerOf(conn *websocket.Conn) *frameReader {
	if r, ok := frameReaders.Load(conn); ok {
		fr, _ := r.(*frameReader) //nolint:errcheck // the map holds only *frameReader
		return fr
	}
	r := &frameReader{frames: make(chan wireFrame, 4096), err: make(chan error, 1)}
	if prev, loaded := frameReaders.LoadOrStore(conn, r); loaded {
		fr, _ := prev.(*frameReader) //nolint:errcheck // the map holds only *frameReader
		return fr
	}
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				r.err <- err
				return
			}
			f := wireFrame{raw: raw}
			if jerr := json.Unmarshal(raw, &f); jerr != nil {
				f.Type = "undecodable"
			}
			r.frames <- f
		}
	}()
	return r
}

func readWireWithin(t *testing.T, conn *websocket.Conn, d time.Duration) (wireFrame, error) {
	t.Helper()
	r := readerOf(conn)
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case f := <-r.frames:
		if f.Type == "undecodable" {
			t.Fatalf("undecodable frame %s", f.raw)
		}
		return f, nil
	case err := <-r.err:
		r.err <- err // a closed connection stays closed for later reads
		return wireFrame{}, err
	case <-timer.C:
		return wireFrame{}, errors.New("no frame within " + d.String())
	}
}

func readWire(t *testing.T, conn *websocket.Conn) wireFrame {
	t.Helper()
	f, err := readWireWithin(t, conn, 5*time.Second)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return f
}

// noFrameWithin fails when a frame arrives within d.
func noFrameWithin(t *testing.T, conn *websocket.Conn, d time.Duration) {
	t.Helper()
	if f, err := readWireWithin(t, conn, d); err == nil {
		t.Fatalf("unexpected frame: %.200s", f.raw)
	}
}

func (f wireFrame) audio(t *testing.T) gatewayproto.AudioPayload {
	t.Helper()
	if f.Type != gatewayproto.FrameEvent || f.Event != gatewayproto.EventAudio {
		t.Fatalf("want an audio event, got %s", f.raw)
	}
	var p gatewayproto.AudioPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// chatState is the state of a chat event and whether it announces audio.
func (f wireFrame) chatState(t *testing.T) (state string, audio bool, hasAudioKey bool) {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if s, isString := p["state"].(string); isString {
		state = s
	}
	v, ok := p["audio"]
	if b, isBool := v.(bool); isBool {
		audio = b
	}
	return state, audio, ok
}

// readTextOfRun reads the frames of a non-streamed reply (agent text,
// lifecycle end, chat final) and returns the chat final.
func readTextOfRun(t *testing.T, conn *websocket.Conn, run string) wireFrame {
	t.Helper()
	for _, want := range []string{"agent", "agent", "chat"} {
		f := readWire(t, conn)
		if f.Event != want || !strings.Contains(string(f.Payload), `"runId":"`+run+`"`) {
			t.Fatalf("want %s event of %s, got %s", want, run, f.raw)
		}
		if want == "chat" {
			return f
		}
	}
	return wireFrame{}
}

// volatile matches the values that differ from run to run: times, the
// connection id and the device tokens.
var volatile = regexp.MustCompile(`"(ts|timestamp|issuedAtMs)":\d+|"(connId|deviceToken)":"[^"]*"`)

func normalized(raw []byte) string {
	return volatile.ReplaceAllStringFunc(string(raw), func(m string) string {
		key, _, _ := strings.Cut(m, ":")
		return key + ":0"
	})
}

// legacyTurns runs the same two turns (one whole reply, one streamed) and
// two chat.aborts (nothing open, a run open) on a client declaring caps
// (none that asks for audio), and returns its hello-ok and every frame it
// received, normalized.
func legacyTurns(t *testing.T, a *audioServer, caps ...string) (hello string, frames []string) {
	t.Helper()
	em, conn, payload := a.connect(t, caps...)
	hello = normalized(payload)
	em.writeReq(t, conn, "s1", "chat.send", map[string]any{"message": "hello", "idempotencyKey": "r1"})
	frames = append(frames, normalized(readWire(t, conn).raw))
	a.reply(t, em, "r1", "**Hi** there. See https://example.com")
	for range 3 {
		frames = append(frames, normalized(readWire(t, conn).raw))
	}
	em.writeReq(t, conn, "s2", "chat.send", map[string]any{"message": "more", "idempotencyKey": "r2"})
	frames = append(frames, normalized(readWire(t, conn).raw))
	a.srv.StreamDelta("device:"+em.deviceID(), "r2", "Part one. ")
	a.reply(t, em, "r2", "Part one. Part two.")
	for range 4 {
		frames = append(frames, normalized(readWire(t, conn).raw))
	}
	// chat.abort with nothing open, then with a run open.
	em.writeReq(t, conn, "a1", "chat.abort", map[string]any{})
	frames = append(frames, normalized(readWire(t, conn).raw))
	em.writeReq(t, conn, "s3", "chat.send", map[string]any{"message": "again", "idempotencyKey": "r3"})
	frames = append(frames, normalized(readWire(t, conn).raw))
	em.writeReq(t, conn, "a2", "chat.abort", map[string]any{"runId": "r3"})
	frames = append(frames, normalized(readWire(t, conn).raw))
	noFrameWithin(t, conn, 300*time.Millisecond)
	return hello, frames
}

// legacyFrames is what a client that does not ask for audio receives for
// legacyTurns, byte for byte apart from times: the frames of this release
// before voice replies existed. Each frame on the wire ends in a newline.
var legacyFrames = []string{
	`{"type":"res","id":"s1","ok":true,"payload":{"runId":"r1","status":"started"}}`,
	`{"type":"event","event":"agent","payload":{"data":{"delta":"**Hi** there. See https://example.com","text":"**Hi** there. See https://example.com"},"runId":"r1","seq":1,"stream":"assistant","ts":0},"seq":1}`,
	`{"type":"event","event":"agent","payload":{"data":{"phase":"end"},"runId":"r1","seq":2,"stream":"lifecycle","ts":0},"seq":2}`,
	`{"type":"event","event":"chat","payload":{"message":{"content":[{"text":"**Hi** there. See https://example.com","type":"text"}],"role":"assistant","text":"**Hi** there. See https://example.com","timestamp":0},"runId":"r1","seq":1,"sessionKey":"","state":"final","stopReason":"stop","usage":{"input":0,"output":0,"totalTokens":0}},"seq":3}`,
	`{"type":"res","id":"s2","ok":true,"payload":{"runId":"r2","status":"started"}}`,
	`{"type":"event","event":"chat","payload":{"deltaText":"Part one. ","message":{"content":[{"text":"Part one. ","type":"text"}],"role":"assistant","text":"Part one. "},"runId":"r2","seq":1,"state":"delta"},"seq":4}`,
	`{"type":"event","event":"agent","payload":{"data":{"delta":"Part one. ","text":"Part one. "},"runId":"r2","seq":1,"stream":"assistant","ts":0},"seq":5}`,
	`{"type":"event","event":"agent","payload":{"data":{"phase":"end"},"runId":"r2","seq":2,"stream":"lifecycle","ts":0},"seq":6}`,
	`{"type":"event","event":"chat","payload":{"message":{"content":[{"text":"Part one. Part two.","type":"text"}],"role":"assistant","text":"Part one. Part two.","timestamp":0},"runId":"r2","seq":2,"sessionKey":"","state":"final","stopReason":"stop","usage":{"input":0,"output":0,"totalTokens":0}},"seq":7}`,
	`{"type":"res","id":"a1","ok":true,"payload":{"aborted":false,"ok":true,"runIds":[]}}`,
	`{"type":"res","id":"s3","ok":true,"payload":{"runId":"r3","status":"started"}}`,
	`{"type":"res","id":"a2","ok":true,"payload":{"aborted":true,"ok":true,"runIds":["r3"]}}`,
}

// A client that does not declare a buffer with reply-audio=N (no such cap,
// a bare reply-audio, or an N that is 0, negative or not a whole number)
// sees exactly the frames it saw before voice replies existed, whether or
// not they are configured: the same hello-ok and the same turn, byte for
// byte.
func TestReplyAudio_UndeclaredClientUnchanged(t *testing.T) {
	plainHello, plain := legacyTurns(t, newAudioServer(t, nil, 0))
	want := make([]string, len(legacyFrames))
	for i, f := range legacyFrames {
		want[i] = f + "\n"
	}
	if !slices.Equal(plain, want) {
		t.Errorf("not configured: frames differ from the legacy sequence:\n%s\nwant\n%s", strings.Join(plain, "\n"), strings.Join(legacyFrames, "\n"))
	}
	for name, caps := range map[string][]string{
		"no cap":   nil,
		"bare":     {gatewayproto.CapReplyAudio},
		"zero":     {"reply-audio=0"},
		"negative": {"reply-audio=-5"},
		"junk":     {"reply-audio=lots", "reply-audio=1.5", "reply-audio="},
	} {
		t.Run(name, func(t *testing.T) {
			speaker := newFakeSpeaker(audioTone(1))
			confHello, conf := legacyTurns(t, newAudioServer(t, speaker, 0), caps...)
			if confHello != plainHello {
				t.Errorf("hello-ok differs with voice replies configured:\n%s\nwant\n%s", confHello, plainHello)
			}
			if strings.Contains(confHello, "replyAudio") || strings.Contains(confHello, `"audio"`) {
				t.Errorf("hello-ok mentions audio to a client that did not ask: %s", confHello)
			}
			if !slices.Equal(conf, want) {
				t.Errorf("frames differ from the legacy sequence:\n%s\nwant\n%s", strings.Join(conf, "\n"), strings.Join(legacyFrames, "\n"))
			}
			if calls := speaker.callList(); len(calls) != 0 {
				t.Errorf("speech synthesized for a client that did not ask: %+v", calls)
			}
		})
	}
}

// The head start is the buffer the client declared: reply-audio=N sends the
// first N seconds at once, then waits for playing time and sends one chunk
// per chunk duration. A reply shorter than N goes out entirely at once.
func TestReplyAudio_LeadFromCap(t *testing.T) {
	for _, seconds := range []int{1, 8} {
		t.Run(strconv.Itoa(seconds), func(t *testing.T) {
			lead := chunksIn(seconds)
			total := lead + 2
			// At the wire rate already: converting several seconds of audio is
			// slow under the race detector, and this test is about pacing.
			tone := SpokenAudio{PCM: tonePCM(replyAudioRate, 440, 0.5, float64(total)*chunkDuration.Seconds()), SampleRate: replyAudioRate, Channels: 1}
			a := newAudioServer(t, newFakeSpeaker(tone), 0)
			em, conn, _ := a.connect(t, replyAudioCap(seconds))
			a.send(t, em, conn, "s1", "r1", "hi")
			a.reply(t, em, "r1", "A reply.")
			readTextOfRun(t, conn, "r1")
			decodeChunks(t, conn, "r1", 1, lead, false)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for seq := uint64(lead + 1); seq <= uint64(total); seq++ {
				if err := a.clk.BlockUntil(ctx, 1); err != nil {
					t.Fatalf("chunk %d: the pacer never waited: %v", seq, err)
				}
				noFrameWithin(t, conn, 50*time.Millisecond)
				a.clk.Advance(chunkDuration)
				decodeChunks(t, conn, "r1", seq, 1, seq == uint64(total))
			}
			noFrameWithin(t, conn, 200*time.Millisecond)
		})
	}
	t.Run("shorter than the buffer", func(t *testing.T) {
		a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
		em, conn, _ := a.connect(t, replyAudioCap(30))
		a.send(t, em, conn, "s1", "r1", "hi")
		a.reply(t, em, "r1", "A reply.")
		readTextOfRun(t, conn, "r1")
		decodeChunks(t, conn, "r1", 1, chunksIn(1), true) // no clock advance
		noFrameWithin(t, conn, 200*time.Millisecond)
	})
}

func helloReplyAudio(t *testing.T, payload json.RawMessage) (*gatewayproto.HelloReplyAudio, []string) {
	t.Helper()
	var h gatewayproto.HelloOk
	if err := json.Unmarshal(payload, &h); err != nil {
		t.Fatal(err)
	}
	return h.ReplyAudio, h.Features.Events
}

// A client that declares reply-audio is told whether it gets voice replies:
// available in pcm_s16le, 16 kHz, mono when Text to speech has a usable
// model and the agent its turns go to has voice replies on; unavailable
// otherwise, and then its turns carry no audio at all.
func TestReplyAudio_ConnectAnswer(t *testing.T) {
	a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
	_, _, payload := a.connect(t, "camera", capAudio)
	ra, events := helloReplyAudio(t, payload)
	want := gatewayproto.HelloReplyAudio{Available: true, Format: "pcm_s16le", SampleRate: 16000, Channels: 1}
	if ra == nil || *ra != want {
		t.Fatalf("replyAudio = %+v, want %+v", ra, want)
	}
	if !slices.Contains(events, "audio") {
		t.Errorf("features.events %v lack audio", events)
	}
	if !strings.Contains(string(payload), `"replyAudio":{"available":true,"format":"pcm_s16le","sampleRate":16000,"channels":1}`) {
		t.Errorf("hello-ok JSON: %s", payload)
	}
	// The shared events list is not changed for later clients.
	if slices.Contains(a.srv.events, "audio") {
		t.Error("the server's events list was changed")
	}

	unavailable := map[string]*audioServer{
		"no speaker":      newAudioServer(t, nil, 0),
		"no usable model": newAudioServer(t, newFakeSpeaker(audioTone(1)), 0),
		"agent off":       newAudioServer(t, newFakeSpeaker(audioTone(1)), 0),
	}
	unavailable["no usable model"].speaker.setProblem("no model in Text to speech")
	unavailable["agent off"].speaker.setOff("main", true)
	for name, s := range unavailable {
		em, conn, payload := s.connect(t, capAudio)
		ra, events := helloReplyAudio(t, payload)
		if ra == nil || ra.Available || ra.Format != "" {
			t.Errorf("%s: replyAudio = %+v, want available false", name, ra)
		}
		if !strings.Contains(string(payload), `"replyAudio":{"available":false}`) {
			t.Errorf("%s: hello-ok JSON: %s", name, payload)
		}
		if slices.Contains(events, "audio") {
			t.Errorf("%s: features.events %v offer audio", name, events)
		}
		s.send(t, em, conn, "s1", "r1", "hi")
		s.reply(t, em, "r1", "Hello there.")
		final := readTextOfRun(t, conn, "r1")
		if _, _, has := final.chatState(t); has {
			t.Errorf("%s: chat final carries audio: %s", name, final.raw)
		}
		noFrameWithin(t, conn, 300*time.Millisecond)
	}
}

// An agent with voice replies off answers in text only: its chat final
// carries no audio key and nothing is synthesized. The switch is read for
// each reply, so turning it back on speaks the next one. An operator client
// (which may pick its agent per message) is offered voice replies whatever
// the device's agent's switch, which then applies to each reply.
func TestReplyAudio_AgentSwitch(t *testing.T) {
	for _, role := range []string{gatewayproto.RoleNode, gatewayproto.RoleOperator} {
		t.Run(role, func(t *testing.T) {
			a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
			a.srv.clock = burstClock{clock.Real}
			if role == gatewayproto.RoleOperator {
				a.speaker.setOff("main", true)
			}
			em := newEmulator(t)
			em.caps, em.role = []string{capAudio}, role
			conn, resp := em.open(t, a.wsURL, "")
			t.Cleanup(func() {
				if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					t.Errorf("close: %v", err)
				}
			})
			if !resp.OK {
				t.Fatalf("connect refused: %+v", resp.Error)
			}
			if ra, _ := helloReplyAudio(t, resp.Payload); ra == nil || !ra.Available {
				t.Fatalf("replyAudio = %+v, want available", ra)
			}
			a.speaker.setOff("main", true)
			a.send(t, em, conn, "s1", "r1", "hi")
			a.reply(t, em, "r1", "Hello there.")
			if _, _, has := readTextOfRun(t, conn, "r1").chatState(t); has {
				t.Error("a reply of an agent with voice replies off announced audio")
			}
			noFrameWithin(t, conn, 200*time.Millisecond)
			if calls := a.speaker.callList(); len(calls) != 0 {
				t.Errorf("speaker called: %+v", calls)
			}

			a.speaker.setOff("main", false)
			a.send(t, em, conn, "s2", "r2", "hi")
			a.reply(t, em, "r2", "Hello again.")
			if _, audio, _ := readTextOfRun(t, conn, "r2").chatState(t); !audio {
				t.Fatal("the reply after the switch was turned on did not announce audio")
			}
			decodeChunks(t, conn, "r2", 1, 4, true)
			if calls := a.speaker.callList(); len(calls) != 1 || calls[0].text != "Hello again." {
				t.Errorf("speaker calls = %+v", calls)
			}
		})
	}
}

// decodeChunks reads n audio events of run and checks each: its own seq
// from 1, the format fields, at most audioChunkBytes of whole samples,
// a frame well under the devices' 24 KB, no frame-level seq, final only on
// the last. It returns the audio they carry.
func decodeChunks(t *testing.T, conn *websocket.Conn, run string, from uint64, n int, last bool) []byte {
	t.Helper()
	pcm := make([]byte, 0, n*audioChunkBytes)
	for i := range n {
		f := readWire(t, conn)
		p := f.audio(t)
		if p.RunID != run || p.Seq != from+uint64(i) {
			t.Fatalf("chunk %d: runId %q seq %d, want %q %d", i, p.RunID, p.Seq, run, from+uint64(i))
		}
		if p.Format != "pcm_s16le" || p.SampleRate != 16000 || p.Error != "" {
			t.Fatalf("chunk %d: %s", i, f.raw)
		}
		if f.Seq != nil {
			t.Fatalf("audio event carries a frame seq: %s", f.raw)
		}
		if len(f.raw) >= 12*1024 {
			t.Fatalf("chunk %d frame is %d bytes; the devices hold 24 KB", i, len(f.raw))
		}
		data, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 || len(data) > audioChunkBytes || len(data)%2 != 0 {
			t.Fatalf("chunk %d carries %d bytes", i, len(data))
		}
		if wantFinal := last && i == n-1; p.Final != wantFinal {
			t.Fatalf("chunk %d final = %v, want %v", i, p.Final, wantFinal)
		}
		pcm = append(pcm, data...)
	}
	return pcm
}

// The text goes first and unchanged (the chat final saying audio follows),
// then the reply's audio, resampled to 16 kHz, in chunks paced to playing
// time: the head start (the declared buffer) at once, then one chunk each 250 ms on
// the server's clock, never ahead of that.
func TestReplyAudio_StreamsPacedAfterText(t *testing.T) {
	tone := longTone()
	a := newAudioServer(t, newFakeSpeaker(tone), 0)
	em, conn, _ := a.connect(t, capAudio)
	a.send(t, em, conn, "s1", "r1", "hi")
	text := "## Hello\n\n**Hi** there, see [the docs](https://example.com/x)."
	a.reply(t, em, "r1", text)

	final := readTextOfRun(t, conn, "r1")
	if state, audio, _ := final.chatState(t); state != "final" || !audio {
		t.Fatalf("chat final = %s, want final with audio: true", final.raw)
	}
	if !strings.Contains(string(final.raw), `"text":"## Hello\n\n**Hi** there, see [the docs](https://example.com/x)."`) {
		t.Errorf("the text changed: %s", final.raw)
	}

	pcm := decodeChunks(t, conn, "r1", 1, leadChunks, false)
	// The next chunk would put audio more than the buffer ahead: it waits.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for seq := uint64(leadChunks + 1); seq <= uint64(longChunks); seq++ {
		if err := a.clk.BlockUntil(ctx, 1); err != nil {
			t.Fatalf("chunk %d: the pacer never waited: %v", seq, err)
		}
		a.clk.Advance(chunkDuration - time.Millisecond)
		noFrameWithin(t, conn, 50*time.Millisecond)
		a.clk.Advance(time.Millisecond)
		pcm = append(pcm, decodeChunks(t, conn, "r1", seq, 1, seq == uint64(longChunks))...)
	}
	noFrameWithin(t, conn, 200*time.Millisecond)

	want, err := resamplePCM(tone.PCM, 24000, 1, 16000)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pcm, want) {
		t.Errorf("audio received (%d bytes) is not the resampled reply (%d bytes)", len(pcm), len(want))
	}
	calls := a.speaker.callList()
	if len(calls) != 1 {
		t.Fatalf("speaker calls = %+v", calls)
	}
	c := calls[0]
	if c.agentID != "main" || c.sessionKey != "agent:main:main" ||
		c.text != "Hello\nHi there, see the docs." {
		t.Errorf("speaker call = %+v", c)
	}
}

// An audio length that is an exact multiple of the chunk size ends with
// final on its last data chunk: no empty extra event.
func TestReplyAudio_ExactMultipleEndsOnLastChunk(t *testing.T) {
	a := newAudioServer(t, newFakeSpeaker(SpokenAudio{PCM: make([]byte, 2*audioChunkBytes), SampleRate: 16000, Channels: 1}), 0)
	em, conn, _ := a.connect(t, capAudio)
	a.send(t, em, conn, "s1", "r1", "hi")
	a.reply(t, em, "r1", "Hi.")
	readTextOfRun(t, conn, "r1")
	decodeChunks(t, conn, "r1", 1, 2, true)
	noFrameWithin(t, conn, 200*time.Millisecond)
}

// A reply longer than max_seconds is cut: the text sent to synthesis at a
// sentence that fits, and the audio itself at the limit. The stream ends
// normally, final on its last chunk.
func TestReplyAudio_MaxSeconds(t *testing.T) {
	a := newAudioServer(t, newFakeSpeaker(audioTone(3)), 2)
	a.srv.clock = burstClock{clock.Real}
	em, conn, _ := a.connect(t, capAudio)
	a.send(t, em, conn, "s1", "r1", "hi")
	a.reply(t, em, "r1", strings.Repeat("A short sentence. ", 20))
	readTextOfRun(t, conn, "r1")
	pcm := decodeChunks(t, conn, "r1", 1, 8, true) // two seconds: 64000 bytes
	if len(pcm) != 2*audioBytesPerSecond {
		t.Errorf("got %d bytes of audio, want two seconds (%d)", len(pcm), 2*audioBytesPerSecond)
	}
	noFrameWithin(t, conn, 200*time.Millisecond)
	if text := a.speaker.callList()[0].text; text != "A short sentence." {
		t.Errorf("text spoken = %q, want the one sentence that fits two seconds", text)
	}
}

// When synthesis fails (or its model has become unusable since the client
// connected) the text is unaffected and the stream ends with one event:
// final, no data, a fixed error code.
func TestReplyAudio_FailureEndsWithOneEvent(t *testing.T) {
	for _, c := range []struct {
		name, code string
		set        func(*fakeSpeaker)
	}{
		{"synthesis fails", "tts_failed", func(f *fakeSpeaker) { f.err = errors.New("provider said: 500 secret detail") }},
		{"no audio", "tts_failed", func(f *fakeSpeaker) { f.audio = SpokenAudio{SampleRate: 24000, Channels: 1} }},
		{"bad rate", "tts_failed", func(f *fakeSpeaker) { f.audio = SpokenAudio{PCM: make([]byte, 100), SampleRate: 96000, Channels: 1} }},
		{"model gone", "tts_unavailable", func(f *fakeSpeaker) { f.setProblem("not on the Models page") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
			em, conn, _ := a.connect(t, capAudio)
			c.set(a.speaker)
			a.send(t, em, conn, "s1", "r1", "hi")
			a.reply(t, em, "r1", "Hello there.")
			if _, audio, _ := readTextOfRun(t, conn, "r1").chatState(t); !audio {
				t.Fatal("chat final did not announce audio")
			}
			f := readWire(t, conn)
			p := f.audio(t)
			want := gatewayproto.AudioPayload{RunID: "r1", Seq: 1, Format: "pcm_s16le", SampleRate: 16000, Final: true, Error: c.code}
			if p != want {
				t.Errorf("end event = %+v, want %+v", p, want)
			}
			if !strings.Contains(string(f.raw), `"data":""`) || strings.Contains(string(f.raw), "secret") {
				t.Errorf("end event JSON: %s", f.raw)
			}
			noFrameWithin(t, conn, 200*time.Millisecond)
		})
	}
}

// Nothing to say, an error reply, a /cancel's own reply and a device command
// are not spoken: their chat final carries no audio and no audio follows.
func TestReplyAudio_NotSpoken(t *testing.T) {
	a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
	em, conn, _ := a.connect(t, capAudio)
	chatID := "device:" + em.deviceID()

	a.send(t, em, conn, "s1", "r1", "hi")
	a.reply(t, em, "r1", "```\n```\n---")
	if _, _, has := readTextOfRun(t, conn, "r1").chatState(t); has {
		t.Error("a reply with nothing to say announced audio")
	}

	a.send(t, em, conn, "s2", "r2", "hi")
	if err := a.srv.DeliverReply(context.Background(), chatID, "r2", "Something went wrong.", nil, bus.OutcomeError); err != nil {
		t.Fatal(err)
	}
	if _, _, has := readTextOfRun(t, conn, "r2").chatState(t); has {
		t.Error("an error reply announced audio")
	}

	a.send(t, em, conn, "s3", "r3", "/cancel")
	a.reply(t, em, "r3", "Nothing was running.")
	if _, _, has := readTextOfRun(t, conn, "r3").chatState(t); has {
		t.Error("a /cancel reply announced audio")
	}

	a.send(t, em, conn, "s4", "r4", "/help")
	if _, _, has := readTextOfRun(t, conn, "r4").chatState(t); has {
		t.Error("a device command's reply announced audio")
	}
	noFrameWithin(t, conn, 200*time.Millisecond)
	if calls := a.speaker.callList(); len(calls) != 0 {
		t.Errorf("speaker called: %+v", calls)
	}
}

// startLongReply runs r1 (longChunks chunks) to the end of its head start
// (leadChunks chunks, the pacer then waiting) on a client that declared
// reply-audio.
func startLongReply(t *testing.T) (*audioServer, *emulator, *websocket.Conn) {
	t.Helper()
	a := newAudioServer(t, newFakeSpeaker(longTone()), 0)
	em, conn, _ := a.connect(t, capAudio)
	a.send(t, em, conn, "s1", "r1", "hi")
	a.reply(t, em, "r1", "A long reply.")
	readTextOfRun(t, conn, "r1")
	decodeChunks(t, conn, "r1", 1, leadChunks, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.clk.BlockUntil(ctx, 1); err != nil {
		t.Fatalf("the pacer never waited: %v", err)
	}
	return a, em, conn
}

// noAudioAfter advances the clock past the whole reply and fails on any
// frame.
func noAudioAfter(t *testing.T, a *audioServer, conn *websocket.Conn) {
	t.Helper()
	a.clk.Advance(time.Minute)
	noFrameWithin(t, conn, 300*time.Millisecond)
}

func abortResponse(t *testing.T, conn *websocket.Conn, id string) (aborted bool, runIDs []string) {
	t.Helper()
	f := readWire(t, conn)
	if f.Type != gatewayproto.FrameRes || f.ID != id {
		t.Fatalf("want the chat.abort response, got %s", f.raw)
	}
	var p struct {
		Aborted bool     `json:"aborted"`
		RunIDs  []string `json:"runIds"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p.Aborted, p.RunIDs
}

// chat.abort for the run (by its runId, or without one) stops its audio at
// once: the response comes next and no audio event of the run follows it,
// not even one that was already waiting for the writer.
func TestReplyAudio_ChatAbortStops(t *testing.T) {
	for name, params := range map[string]map[string]any{
		"with runId":    {"runId": "r1"},
		"without runId": {},
	} {
		t.Run(name, func(t *testing.T) {
			a, em, conn := startLongReply(t)
			lc := liveConnOf(t, a, em)
			em.writeReq(t, conn, "a1", "chat.abort", params)
			aborted, ids := abortResponse(t, conn, "a1")
			if !aborted || !slices.Equal(ids, []string{"r1"}) {
				t.Errorf("abort response aborted=%v runIds=%v, want true [r1]", aborted, ids)
			}
			noAudioAfter(t, a, conn)
			audioDrained(t, lc)
			// Aborting again: nothing left to stop.
			em.writeReq(t, conn, "a2", "chat.abort", params)
			if aborted, _ := abortResponse(t, conn, "a2"); aborted {
				t.Error("second abort stopped something")
			}
		})
	}
}

// chat.abort for another run leaves the audio alone.
func TestReplyAudio_ChatAbortOtherRun(t *testing.T) {
	a, em, conn := startLongReply(t)
	em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "other"})
	if aborted, _ := abortResponse(t, conn, "a1"); aborted {
		t.Error("abort of another run stopped something")
	}
	a.clk.Advance(chunkDuration)
	decodeChunks(t, conn, "r1", uint64(leadChunks+1), 1, false)
}

// A /cancel sent as a message stops the audio before the agent even sees it.
func TestReplyAudio_CancelStops(t *testing.T) {
	a, em, conn := startLongReply(t)
	a.send(t, em, conn, "s2", "r2", "/cancel")
	noAudioAfter(t, a, conn)
}

// Synthesis still running is cancelled through its context by an abort, the
// connection closing and a shutdown; an abort sends no audio event at all.
func TestReplyAudio_SynthesisCancelled(t *testing.T) {
	start := func(t *testing.T) (*audioServer, *emulator, *websocket.Conn) {
		t.Helper()
		sp := newFakeSpeaker(audioTone(1))
		sp.hold = make(chan struct{})
		a := newAudioServer(t, sp, 0)
		em, conn, _ := a.connect(t, capAudio)
		a.send(t, em, conn, "s1", "r1", "hi")
		a.reply(t, em, "r1", "Hello.")
		readTextOfRun(t, conn, "r1")
		waitFor(t, "synthesis to start", func() bool { return len(sp.callList()) == 1 })
		return a, em, conn
	}
	cancelled := func(t *testing.T, sp *fakeSpeaker) {
		t.Helper()
		select {
		case <-sp.cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("synthesis was not cancelled")
		}
	}

	t.Run("abort", func(t *testing.T) {
		a, em, conn := start(t)
		em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "r1"})
		if aborted, _ := abortResponse(t, conn, "a1"); !aborted {
			t.Error("abort during synthesis reported nothing stopped")
		}
		cancelled(t, a.speaker)
		noAudioAfter(t, a, conn)
	})
	t.Run("connection closed", func(t *testing.T) {
		a, em, conn := start(t)
		lc := liveConnOf(t, a, em)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		cancelled(t, a.speaker)
		audioDrained(t, lc)
	})
	t.Run("shutdown", func(t *testing.T) {
		a, _, conn := start(t)
		closed := make(chan struct{})
		go func() {
			a.srv.CloseAll(context.Background())
			close(closed)
		}()
		// A promised stream that the client did not stop ends with the
		// interrupted event, then the going-away close.
		p := readWire(t, conn).audio(t)
		want := gatewayproto.AudioPayload{RunID: "r1", Seq: 1, Format: "pcm_s16le", SampleRate: 16000, Final: true, Error: "interrupted"}
		if p != want {
			t.Errorf("end event = %+v, want %+v", p, want)
		}
		cancelled(t, a.speaker)
		wantClose(t, conn, websocket.CloseGoingAway)
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("CloseAll did not return")
		}
	})
}

// A shutdown while audio is going out ends it with one interrupted event
// numbered after the last chunk written; nothing of it follows.
func TestReplyAudio_ShutdownMidStream(t *testing.T) {
	a, _, conn := startLongReply(t)
	go a.srv.CloseAll(context.Background())
	p := readWire(t, conn).audio(t)
	want := gatewayproto.AudioPayload{RunID: "r1", Seq: uint64(leadChunks + 1), Format: "pcm_s16le", SampleRate: 16000, Final: true, Error: "interrupted"}
	if p != want {
		t.Errorf("end event = %+v, want %+v", p, want)
	}
	wantClose(t, conn, websocket.CloseGoingAway)
}

func wantClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	_, err := readWireWithin(t, conn, 5*time.Second)
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("want close %d, got %v", code, err)
	}
}

// nextAudio advances the fake clock one chunk duration once the pacer
// waits, and reads the one audio event that then goes out.
func nextAudio(t *testing.T, a *audioServer, conn *websocket.Conn) gatewayproto.AudioPayload {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.clk.BlockUntil(ctx, 1); err != nil {
		t.Fatalf("the pacer never waited: %v", err)
	}
	a.clk.Advance(chunkDuration)
	return readWire(t, conn).audio(t)
}

// One stream at a time: a reply that comes while another's audio is going
// out gets its text and its chat final (audio: true) at once, but its audio
// only after the earlier stream's final event, continuing its pace with no
// second head start. A third reply while both are busy is not spoken.
func TestReplyAudio_OneStreamAtATime(t *testing.T) {
	a, em, conn := startLongReply(t) // r1: its head start sent, 8 chunks to come
	a.send(t, em, conn, "s2", "r2", "and another")
	a.reply(t, em, "r2", "Second reply.")
	if _, audio, _ := readTextOfRun(t, conn, "r2").chatState(t); !audio {
		t.Fatal("r2's chat final did not announce audio")
	}
	waitFor(t, "r2's synthesis", func() bool { return len(a.speaker.callList()) == 2 })
	a.send(t, em, conn, "s3", "r3", "and a third")
	a.reply(t, em, "r3", "Third reply.")
	if _, _, has := readTextOfRun(t, conn, "r3").chatState(t); has {
		t.Error("a third reply while two are held announced audio")
	}
	label := func(run string, seq uint64, final bool) string {
		return run + "/" + strconv.FormatUint(seq, 10) + map[bool]string{true: "F"}[final]
	}
	var want []string
	for seq := uint64(leadChunks + 1); seq <= uint64(longChunks); seq++ { // r1's last 8
		want = append(want, label("r1", seq, seq == uint64(longChunks)))
	}
	for seq := uint64(1); seq <= 4; seq++ { // then r2's first 4, each paced
		want = append(want, label("r2", seq, false))
	}
	got := make([]string, 0, len(want))
	for range want {
		p := nextAudio(t, a, conn)
		got = append(got, label(p.RunID, p.Seq, p.Final))
	}
	if !slices.Equal(got, want) {
		t.Errorf("audio order %v\nwant %v", got, want)
	}
	noFrameWithin(t, conn, 200*time.Millisecond)
	if n := len(a.speaker.callList()); n != 2 {
		t.Errorf("%d syntheses, want 2", n)
	}
}

// Aborting the stream going out lets the waiting one start, from a fresh
// head start; aborting the waiting one removes it without a sound.
func TestReplyAudio_AbortInQueue(t *testing.T) {
	start := func(t *testing.T) (*audioServer, *emulator, *websocket.Conn) {
		t.Helper()
		a, em, conn := startLongReply(t)
		a.send(t, em, conn, "s2", "r2", "and another")
		a.reply(t, em, "r2", "Second reply.")
		readTextOfRun(t, conn, "r2")
		waitFor(t, "r2's synthesis", func() bool { return len(a.speaker.callList()) == 2 })
		return a, em, conn
	}
	t.Run("the playing one", func(t *testing.T) {
		a, em, conn := start(t)
		em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "r1"})
		if aborted, ids := abortResponse(t, conn, "a1"); !aborted || !slices.Equal(ids, []string{"r1"}) {
			t.Errorf("abort = %v %v, want true [r1]", aborted, ids)
		}
		decodeChunks(t, conn, "r2", 1, leadChunks, false) // its head start at once
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.clk.BlockUntil(ctx, 1); err != nil { // then it waits
			t.Fatalf("the pacer never waited after r2's head start: %v", err)
		}
		noFrameWithin(t, conn, 100*time.Millisecond)
	})
	t.Run("the waiting one", func(t *testing.T) {
		a, em, conn := start(t)
		em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "r2"})
		if aborted, ids := abortResponse(t, conn, "a1"); !aborted || !slices.Equal(ids, []string{"r2"}) {
			t.Errorf("abort = %v %v, want true [r2]", aborted, ids)
		}
		for seq := uint64(leadChunks + 1); seq <= uint64(longChunks); seq++ {
			if p := nextAudio(t, a, conn); p.RunID != "r1" || p.Seq != seq {
				t.Fatalf("got %+v, want r1 seq %d", p, seq)
			}
		}
		noAudioAfter(t, a, conn)
	})
}

// A run the client asked to stop is never spoken, even when its reply
// arrives after the stop (the agent had finished before the /cancel
// reached it).
func TestReplyAudio_NeverSpokenAfterStop(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *emulator, *websocket.Conn){
		"chat.abort with runId": func(t *testing.T, em *emulator, conn *websocket.Conn) {
			t.Helper()
			em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "r1"})
			abortResponse(t, conn, "a1")
		},
		"chat.abort without runId": func(t *testing.T, em *emulator, conn *websocket.Conn) {
			t.Helper()
			em.writeReq(t, conn, "a1", "chat.abort", map[string]any{})
			abortResponse(t, conn, "a1")
		},
		"/cancel": func(t *testing.T, em *emulator, conn *websocket.Conn) {
			t.Helper()
			em.writeReq(t, conn, "s2", "chat.send", map[string]any{"message": "/cancel", "idempotencyKey": "r2"})
			readWire(t, conn)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
			em, conn, _ := a.connect(t, capAudio)
			a.send(t, em, conn, "s1", "r1", "hi")
			stop(t, em, conn)
			a.reply(t, em, "r1", "Here is the answer.")
			if _, _, has := readTextOfRun(t, conn, "r1").chatState(t); has {
				t.Error("the stopped run's chat final announced audio")
			}
			noFrameWithin(t, conn, 300*time.Millisecond)
			if calls := a.speaker.callList(); len(calls) != 0 {
				t.Errorf("speaker called: %+v", calls)
			}
		})
	}
}

// A stop that lands while the reply is being delivered (its text being
// prepared, its run not yet ended) still means the run is never spoken:
// the reply's text arrives after the stop's answer, without audio.
func TestReplyAudio_StopDuringDelivery(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *emulator, *websocket.Conn){
		"chat.abort": func(t *testing.T, em *emulator, conn *websocket.Conn) {
			t.Helper()
			em.writeReq(t, conn, "a1", "chat.abort", map[string]any{"runId": "r1"})
			if aborted, _ := abortResponse(t, conn, "a1"); !aborted {
				t.Error("the abort found nothing to stop")
			}
		},
		"/cancel": func(t *testing.T, em *emulator, conn *websocket.Conn) {
			t.Helper()
			em.writeReq(t, conn, "s2", "chat.send", map[string]any{"message": "/cancel", "idempotencyKey": "r2"})
			if f := readWire(t, conn); f.ID != "s2" {
				t.Fatalf("want the /cancel ack, got %s", f.raw)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAudioServer(t, newFakeSpeaker(audioTone(1)), 0)
			em, conn, _ := a.connect(t, capAudio)
			a.send(t, em, conn, "s1", "r1", "hi")
			a.srv.replyDelivering = func(runID string) {
				if runID == "r1" {
					stop(t, em, conn)
				}
			}
			a.reply(t, em, "r1", "Here is the answer.")
			if _, _, has := readTextOfRun(t, conn, "r1").chatState(t); has {
				t.Error("a run stopped during delivery announced audio")
			}
			noFrameWithin(t, conn, 300*time.Millisecond)
			if calls := a.speaker.callList(); len(calls) != 0 {
				t.Errorf("speaker called: %+v", calls)
			}
		})
	}
}

// slotHarness is a connection whose writer is not running yet, so the audio
// handed to it stays in its slot: the window between a chunk's hand-over
// and its write.
type slotHarness struct {
	srv    *Server
	lc     *liveConn
	client *websocket.Conn
}

func newSlotHarness(t *testing.T, audio SpokenAudio) *slotHarness {
	t.Helper()
	server, client := wsPair(t)
	srv := &Server{clock: clock.NewFake(time.Unix(1_800_000_000, 0))}
	srv.SetReplySpeaker(newFakeSpeaker(audio))
	lc := &liveConn{cw: newConnWriter(server), replyAudio: true}
	t.Cleanup(func() {
		lc.cw.close()
		lc.closeAudio()
	})
	return &slotHarness{srv: srv, lc: lc, client: client}
}

// speak starts run r1's voice reply and waits until a chunk is in the slot
// and, for a reply of one chunk, until the stream's goroutine has handed
// over its last chunk.
func (h *slotHarness) speak(t *testing.T, oneChunk bool) {
	t.Helper()
	sent := make(chan struct{}, 1)
	h.srv.replyAudioSent = func(string) { sent <- struct{}{} }
	h.lc.mu.Lock()
	st := h.lc.openAudioLocked("r1", "agent:main:main")
	h.lc.mu.Unlock()
	go h.srv.speakReply(h.lc, st, "main", "Hello.")
	waitFor(t, "a chunk in the slot", func() bool { return len(h.lc.cw.audio) == 1 })
	if oneChunk {
		select {
		case <-sent:
		case <-time.After(5 * time.Second):
			t.Fatal("the last chunk was never handed over")
		}
	}
}

// A chunk handed to the writer but not yet written still belongs to a live
// stream, the last one included: an abort finds the stream and the chunk is
// never written; a shutdown ends the stream with its interrupted event.
func TestReplyAudio_ChunkInSlot(t *testing.T) {
	for name, pcm := range map[string]int{"final chunk": 1000, "mid-stream chunk": 3 * audioChunkBytes} {
		t.Run(name+", abort", func(t *testing.T) {
			h := newSlotHarness(t, SpokenAudio{PCM: make([]byte, pcm), SampleRate: 16000, Channels: 1})
			h.speak(t, pcm <= audioChunkBytes)
			if ids := h.lc.silenceAudio("agent:main:main", "r1"); !slices.Equal(ids, []string{"r1"}) {
				t.Fatalf("silenced %v, want [r1]", ids)
			}
			h.lc.cw.send(gatewayproto.NewOKResponse("a1", nil))
			go h.lc.cw.run()
			if f := readWire(t, h.client); f.ID != "a1" {
				t.Fatalf("first frame %s, want the abort response", f.raw)
			}
			noFrameWithin(t, h.client, 300*time.Millisecond)
		})
		t.Run(name+", shutdown", func(t *testing.T) {
			h := newSlotHarness(t, SpokenAudio{PCM: make([]byte, pcm), SampleRate: 16000, Channels: 1})
			h.speak(t, pcm <= audioChunkBytes)
			if !h.lc.interruptAudio() {
				t.Fatal("no stream to interrupt")
			}
			go h.lc.cw.run()
			p := readWire(t, h.client).audio(t)
			want := gatewayproto.AudioPayload{RunID: "r1", Seq: 1, Format: "pcm_s16le", SampleRate: 16000, Final: true, Error: "interrupted"}
			if p != want {
				t.Errorf("end event = %+v, want %+v", p, want)
			}
			noFrameWithin(t, h.client, 300*time.Millisecond)
		})
	}
}

// A chat final that could not be queued (the connection closing) starts no
// synthesis: nobody would hear it.
func TestReplyAudio_NoSynthesisWithoutChatFinal(t *testing.T) {
	h := newSlotHarness(t, audioTone(1))
	h.lc.startRun("r1", "agent:main:main", false)
	h.lc.cw.close()
	h.srv.emitReplyFor(h.lc, "r1", "agent:main:main", "Hello there.", nil, bus.OutcomeOK)
	// A started stream stays registered until its goroutine ends it, so
	// none registered now means none was started.
	if n := len(h.lc.streams(func(*audioStream) bool { return true })); n != 0 {
		t.Errorf("%d streams left registered", n)
	}
	h.lc.closeAudio()                     // returns: no goroutine counted
	sp, _ := h.srv.speaker.(*fakeSpeaker) //nolint:errcheck // set by newSlotHarness
	if calls := sp.callList(); len(calls) != 0 {
		t.Errorf("synthesized for a closed connection: %+v", calls)
	}
}

// burstClock is a clock on which every wait is already over: the pacer then
// sends as fast as the writer takes chunks.
type burstClock struct{ clock.Clock }

func (burstClock) Until(time.Time) time.Duration { return 0 }

// A client that reads slowly, on small socket buffers, is not
// disconnected by its audio: the writer blocks on the socket, chunks wait
// for it in their slot instead of filling the connection's queue, and other
// frames still get through.
func TestReplyAudio_SlowReaderKeepsConnection(t *testing.T) {
	a := newAudioServer(t, newFakeSpeaker(audioTone(10)), 0) // 40 chunks
	a.srv.clock = burstClock{clock.Real}
	em := newEmulator(t)
	em.caps = []string{capAudio}
	em.dialer = &websocket.Dialer{NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if tc, ok := c.(*net.TCPConn); ok {
			if berr := tc.SetReadBuffer(4096); berr != nil {
				return nil, berr
			}
		}
		return c, err
	}}
	conn, resp := em.open(t, a.wsURL, "")
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("close: %v", err)
		}
	})
	if !resp.OK {
		t.Fatalf("connect refused: %+v", resp.Error)
	}
	var lc *liveConn
	waitFor(t, "the connection", func() bool {
		v, ok := a.srv.conns.Load("device:" + em.deviceID())
		if !ok {
			return false
		}
		lc, ok = v.(*liveConn)
		return ok
	})
	if tc, ok := lc.cw.conn.NetConn().(*net.TCPConn); ok {
		if err := tc.SetWriteBuffer(4096); err != nil {
			t.Fatal(err)
		}
	}
	// Reads one frame at a time, sleeping between them, never ahead.
	read := func() wireFrame {
		t.Helper()
		time.Sleep(15 * time.Millisecond)
		if n := len(lc.cw.queue); n > 1 {
			t.Fatalf("%d frames wait in the queue; audio must not fill it", n)
		}
		if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		f := wireFrame{raw: raw}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	em.writeReq(t, conn, "s1", "chat.send", map[string]any{"message": "hi", "idempotencyKey": "r1"})
	read()
	a.srv.DeliverReply(context.Background(), "device:"+em.deviceID(), "r1", "A long reply.", nil, bus.OutcomeOK) //nolint:errcheck // checked by the frames that follow
	for range 3 {
		read()
	}
	chunks, health, slotFull := 0, false, false
	for chunks < 40 || !health {
		if chunks == 10 {
			em.writeReq(t, conn, "h1", "health", nil)
		}
		slotFull = slotFull || len(lc.cw.audio) == 1
		f := read()
		switch {
		case f.Event == "audio":
			chunks++
			if p := f.audio(t); p.Seq != uint64(chunks) || p.Final != (chunks == 40) {
				t.Fatalf("chunk %d: %.80s", chunks, f.raw)
			}
		case f.ID == "h1":
			health = true
		default:
			t.Fatalf("unexpected frame %.200s", f.raw)
		}
	}
	if !slotFull {
		t.Error("a chunk never waited for the writer: the test did not hold the writer back")
	}
}

// liveConnOf is the server side of em's connection.
func liveConnOf(t *testing.T, a *audioServer, em *emulator) *liveConn {
	t.Helper()
	var lc *liveConn
	waitFor(t, "the connection", func() bool {
		v, ok := a.srv.conns.Load("device:" + em.deviceID())
		if !ok {
			return false
		}
		lc, ok = v.(*liveConn)
		return ok
	})
	return lc
}

// audioDrained fails unless every voice reply of lc has ended: none
// registered and every goroutine they started returned.
func audioDrained(t *testing.T, lc *liveConn) {
	t.Helper()
	waitFor(t, "the voice replies to end", func() bool {
		return len(lc.streams(func(*audioStream) bool { return true })) == 0
	})
	done := make(chan struct{})
	go func() {
		lc.audioWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a voice reply's goroutine is still running")
	}
}

// syncBuf is a log sink safe for the server's goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// connectAcceptedLog is the fields of the "connect accepted" line in logs.
func connectAcceptedLog(t *testing.T, logs string) map[string]any {
	t.Helper()
	for line := range strings.Lines(logs) {
		var f map[string]any
		if json.Unmarshal([]byte(line), &f) == nil && f["message"] == "connect accepted" {
			return f
		}
	}
	t.Fatalf("no connect accepted line in:\n%s", logs)
	return nil
}

// The connect accepted line records what the client declared: its client
// fields and caps, bounded and with control characters replaced, and, when
// it asked for voice replies, the seconds it declared and whether it gets
// them.
func TestConnectAcceptedLog(t *testing.T) {
	many := make([]string, 0, maxLoggedCaps+4)
	many = append(many, "bad\ncap\x1b[31m", strings.Repeat("x", maxLoggedFieldLen+10))
	for i := len(many); i < maxLoggedCaps+4; i++ {
		many = append(many, "cap"+strconv.Itoa(i))
	}
	wantMany := []any{"bad?cap?[31m", strings.Repeat("x", maxLoggedFieldLen-3) + "..."}
	for i := 2; i < maxLoggedCaps; i++ {
		wantMany = append(wantMany, "cap"+strconv.Itoa(i))
	}
	wantMany = append(wantMany, "+4 more")
	for _, tc := range []struct {
		name      string
		speaker   *fakeSpeaker
		caps      []string
		wantCaps  []any
		wantAudio any // replyAudio field; nil: absent
		wantSecs  any // replyAudioSeconds field; nil: absent
	}{
		{"voice replies given", newFakeSpeaker(audioTone(1)), []string{"camera", capAudio}, []any{"camera", capAudio}, true, float64(testLeadSeconds)},
		{"voice replies off", nil, []string{replyAudioCap(5)}, []any{replyAudioCap(5)}, false, float64(5)},
		{"not asked, caps bounded", nil, many, wantMany, nil, nil},
		{"no caps", nil, nil, []any{}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := &syncBuf{}
			restore := logger.RedirectForTest(logs)
			defer restore()
			a := newAudioServer(t, tc.speaker, 0)
			em, _, _ := a.connect(t, tc.caps...)
			f := connectAcceptedLog(t, logs.String())
			for k, want := range map[string]any{
				"deviceId": em.deviceID(), "role": gatewayproto.RoleNode, "clientId": "rabbit-r1",
				"displayName": "", "version": "1.0", "platform": "rabbit", "mode": gatewayproto.ModeNode,
			} {
				if f[k] != want {
					t.Errorf("%s = %#v, want %#v", k, f[k], want)
				}
			}
			if got, ok := f["caps"].([]any); !ok || !slices.Equal(got, tc.wantCaps) {
				t.Errorf("caps = %#v, want %#v", f["caps"], tc.wantCaps)
			}
			if f["replyAudio"] != tc.wantAudio || f["replyAudioSeconds"] != tc.wantSecs {
				t.Errorf("replyAudio = %#v, replyAudioSeconds = %#v, want %#v, %#v", f["replyAudio"], f["replyAudioSeconds"], tc.wantAudio, tc.wantSecs)
			}
		})
	}
}

// logSafe replaces non-graphic characters and cuts long strings by runes.
func TestLogSafe(t *testing.T) {
	long := strings.Repeat("é", maxLoggedFieldLen+1)
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"Alice's R1", "Alice's R1"},
		{"a\r\nb\tc\x00d\u202ee", "a??b?c?d?e"},
		{strings.Repeat("é", maxLoggedFieldLen), strings.Repeat("é", maxLoggedFieldLen)},
		{long, strings.Repeat("é", maxLoggedFieldLen-3) + "..."},
	} {
		if got := logSafe(tc.in); got != tc.want {
			t.Errorf("logSafe(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
