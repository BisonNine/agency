/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"context"
	"encoding/base64"
	"slices"
	"sync"
	"time"

	"go.bison9.com/agency/gatewayproto"
	"go.bison9.com/agency/logger"
)

// Voice replies (docs/device-protocol.md, "Voice replies"): a client that
// declares gatewayproto.CapReplyAudio in its connect caps, on a channel
// with channels.device.reply_audio.model set, gets the final reply of each
// of its runs spoken, after the run's chat final event, as audio events of
// at most audioChunkBytes of PCM each.
const (
	replyAudioRate     = 16000
	replyAudioChannels = 1
	// audioChunkBytes is the raw audio in one event: 250 ms at 16 kHz,
	// 16-bit mono, about 10.7 KB once base64-encoded. Even, so a chunk is
	// always whole samples.
	audioChunkBytes = 8000
	// audioBytesPerSecond is the rate of the audio sent.
	audioBytesPerSecond = replyAudioRate * 2 * replyAudioChannels
	// audioLead is how far audio may run ahead of playing time: the first
	// second goes at once, then one chunk per chunk duration.
	audioLead = time.Second
	// audioCloseGrace bounds how long a stop waits for the writer to send
	// the events that end interrupted audio before it closes the socket.
	audioCloseGrace = 2 * time.Second
)

// The error codes of an audio event that ends a stream without (all of)
// its audio. Fixed strings: never provider text.
const (
	// audioErrUnavailable: no usable text-to-speech model.
	audioErrUnavailable = "tts_unavailable"
	// audioErrFailed: synthesis failed or returned nothing usable.
	audioErrFailed = "tts_failed"
	// audioErrInterrupted: the server stopped (shutdown or a reload).
	audioErrInterrupted = "interrupted"
)

// ReplyAudioOptions is channels.device.reply_audio as the server uses it:
// Model "" turns voice replies off; MaxSeconds 0 is no limit.
type ReplyAudioOptions struct {
	Model      string
	Voice      string
	MaxSeconds int
}

// SpokenAudio is synthesized speech: 16-bit signed little-endian PCM at
// SampleRate with Channels interleaved channels.
type SpokenAudio struct {
	PCM        []byte
	SampleRate int
	Channels   int
}

// ReplySpeaker synthesizes the device channel's voice replies. It lives
// outside the package (the agent loop has the models), injected with
// SetReplySpeaker.
type ReplySpeaker interface {
	// ReplyAudioProblem says why model (a model name or id) can't speak
	// replies now; "" when it can.
	ReplyAudioProblem(model string) string
	// SpeakReply speaks text with model and voice (empty: the model's
	// default) for agentID's reply in session sessionKey, billed to that
	// agent. ctx ends it.
	SpeakReply(ctx context.Context, agentID, sessionKey, model, voice, text string) (SpokenAudio, error)
}

// SetReplySpeaker installs the speaker voice replies are made with; without
// one no client is offered them.
func (s *Server) SetReplySpeaker(sp ReplySpeaker) { s.speaker = sp }

// replyAudioAnswer is hello-ok's answer to a client that declared
// CapReplyAudio: available, in the one format sent, when a model is
// configured and usable now.
func (s *Server) replyAudioAnswer() *gatewayproto.HelloReplyAudio {
	model := s.opts.ReplyAudio.Model
	if model == "" || s.speaker == nil {
		return &gatewayproto.HelloReplyAudio{}
	}
	if problem := s.speaker.ReplyAudioProblem(model); problem != "" {
		s.warnOnce("reply audio|"+model+"|"+problem, "device voice replies are off: the model can't speak", map[string]any{
			"model": model, "reason": problem,
		})
		return &gatewayproto.HelloReplyAudio{}
	}
	return &gatewayproto.HelloReplyAudio{
		Available: true, Format: gatewayproto.AudioFormatPCMS16LE,
		SampleRate: replyAudioRate, Channels: replyAudioChannels,
	}
}

// What a new voice reply does while an earlier one of the same connection
// is still going out: a device has one speaker, so only one stream plays
// at a time. replyAudioPolicy picks the rule.
const (
	// audioQueue: the new reply's audio waits until the earlier stream has
	// ended (its final event written), its synthesis running meanwhile. A
	// connection holds at most maxAudioStreams streams; a reply beyond them
	// is not spoken at all.
	audioQueue = iota
	// audioReplace: the new reply's audio stops the earlier stream, which
	// ends with an interrupted final event.
	audioReplace
)

// replyAudioPolicy is the rule in force (docs/device-protocol.md, "Voice
// replies").
const replyAudioPolicy = audioQueue

// maxAudioStreams bounds, under audioQueue, the voice replies a connection
// holds: the one going out and one waiting, so a burst of replies costs at
// most two syntheses and holds at most two replies' audio.
const maxAudioStreams = 2

// audioStream is one run's voice reply on a connection, from its chat final
// event until its last audio event is written or it is stopped.
type audioStream struct {
	runID string
	scope string
	ctx   context.Context
	stop  context.CancelFunc
	// prev is the stream that goes out before this one (nil: none); this
	// one sends nothing until prev is done.
	prev *audioStream
	// done is closed when the stream halts.
	done chan struct{}

	mu sync.Mutex
	// halted: nothing more of the stream is written, because its final
	// event was claimed by the writer, or it was stopped. written is the
	// seq of the last audio event the writer claimed. sending: a chunk has
	// been handed to the writer.
	halted  bool
	written uint64
	sending bool
}

func newAudioStream(runID, scope string, prev *audioStream) *audioStream {
	ctx, stop := context.WithCancel(context.Background())
	return &audioStream{runID: runID, scope: scope, ctx: ctx, stop: stop, prev: prev, done: make(chan struct{})}
}

// claim is the writer's check before it writes chunk seq: false when the
// stream has been halted, so nothing of it follows a stop. Claiming the
// final chunk halts the stream.
func (st *audioStream) claim(seq uint64, final bool) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.halted {
		return false
	}
	st.written = seq
	if final {
		st.halted = true
		close(st.done)
	}
	return true
}

// halt stops the stream and cancels its synthesis and pacing; stopped is
// false when it had already halted (its final event claimed by the writer,
// or stopped before). With a code, a stream it stops gets end: the event
// that ends it (final, no data, that error), numbered after the last one
// written. wasSending reports whether any of its audio was handed over.
func (st *audioStream) halt(code string) (stopped, wasSending bool, end *gatewayproto.AudioPayload) {
	st.mu.Lock()
	defer st.mu.Unlock()
	defer st.stop()
	if st.halted {
		return false, false, nil
	}
	st.halted = true
	close(st.done)
	if code == "" {
		return true, st.sending, nil
	}
	return true, st.sending, &gatewayproto.AudioPayload{
		RunID: st.runID, Seq: st.written + 1, Format: gatewayproto.AudioFormatPCMS16LE,
		SampleRate: replyAudioRate, Final: true, Error: code,
	}
}

// isHalted reports whether the stream has halted.
func (st *audioStream) isHalted() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.halted
}

// handingOver records that a chunk of the stream is being handed to the
// writer.
func (st *audioStream) handingOver() {
	st.mu.Lock()
	st.sending = true
	st.mu.Unlock()
}

// audioFrame is one audio chunk waiting for the writer.
type audioFrame struct {
	stream  *audioStream
	payload gatewayproto.AudioPayload
}

// openAudioLocked registers the voice reply of run runID in scope, after
// the connection's earlier ones, and counts its goroutine. It returns nil
// when the connection has closed or, under audioQueue, already holds
// maxAudioStreams streams; under audioReplace, ended holds the events that
// end the streams it stopped, to be queued before anything of this run.
// Called with lc.mu held.
func (lc *liveConn) openAudioLocked(runID, scope string) (st *audioStream, ended []gatewayproto.AudioPayload) {
	if lc.audioClosed {
		return nil, nil
	}
	var live []*audioStream
	for _, o := range lc.audio {
		if !o.isHalted() {
			live = append(live, o)
		}
	}
	var prev *audioStream
	switch replyAudioPolicy {
	case audioReplace:
		for _, o := range live {
			if _, _, end := o.halt(audioErrInterrupted); end != nil {
				ended = append(ended, *end)
			}
		}
	default:
		if len(live) >= maxAudioStreams {
			return nil, nil
		}
		if len(live) > 0 {
			prev = live[len(live)-1]
		}
	}
	st = newAudioStream(runID, scope, prev)
	lc.audio = append(lc.audio, st)
	lc.audioWG.Add(1)
	return st, ended
}

// abandonAudio undoes openAudioLocked for a stream whose goroutine never
// started.
func (lc *liveConn) abandonAudio(st *audioStream) {
	st.halt("")
	lc.dropAudio(st)
	lc.audioWG.Done()
}

// dropAudio forgets a stream that has ended.
func (lc *liveConn) dropAudio(st *audioStream) {
	lc.mu.Lock()
	lc.audio = slices.DeleteFunc(lc.audio, func(o *audioStream) bool { return o == st })
	lc.mu.Unlock()
}

// streams returns the connection's voice replies that match keep, in the
// order they go out.
func (lc *liveConn) streams(keep func(*audioStream) bool) []*audioStream {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	var out []*audioStream
	for _, st := range lc.audio {
		if keep(st) {
			out = append(out, st)
		}
	}
	return out
}

// silenceAudio stops, without another event, the voice replies the client
// asked to stop: of run runID in scope, or with no runID every one in scope.
// It returns the runs whose audio it stopped. The writer sends nothing of
// them from now on, so audio already waiting is dropped too. The device
// stops playing what it had of them, so the next stream's pacing starts
// afresh.
func (lc *liveConn) silenceAudio(scope, runID string) []string {
	var ids []string
	restart := false
	for _, st := range lc.streams(func(st *audioStream) bool {
		return st.scope == scope && (runID == "" || st.runID == runID)
	}) {
		if stopped, sending, _ := st.halt(""); stopped {
			ids = append(ids, st.runID)
			restart = restart || sending
		}
	}
	if restart {
		lc.mu.Lock()
		lc.audioPlayhead = time.Time{}
		lc.mu.Unlock()
	}
	slices.Sort(ids)
	return ids
}

// interruptAudio ends every voice reply not yet ended, in order, with the
// interrupted event, queued behind what is already queued, and reports
// whether there was any.
func (lc *liveConn) interruptAudio() bool {
	sent := false
	for _, st := range lc.streams(func(*audioStream) bool { return true }) {
		if _, _, t := st.halt(audioErrInterrupted); t != nil {
			lc.cw.send(gatewayproto.NewEvent(gatewayproto.EventAudio, *t, nil))
			sent = true
		}
	}
	return sent
}

// closeAudio stops every voice reply of a connection that has closed, lets
// no new one start, and waits for their goroutines to end.
func (lc *liveConn) closeAudio() {
	lc.mu.Lock()
	lc.audioClosed = true
	lc.mu.Unlock()
	for _, st := range lc.streams(func(*audioStream) bool { return true }) {
		st.halt("")
	}
	lc.audioWG.Wait()
}

// awaitTurn waits until the streams before st are done: false when st is
// stopped first.
func (st *audioStream) awaitTurn() bool {
	if st.prev == nil {
		return st.ctx.Err() == nil
	}
	select {
	case <-st.prev.done:
		return st.ctx.Err() == nil
	case <-st.ctx.Done():
		return false
	}
}

// speakReply synthesizes the reply text of run st for agentID, then, once
// the streams before it are done, sends it paced. Run as the stream's
// goroutine; the stream stays registered (an abort finds it, a shutdown
// ends it) until its final event is written or it is stopped.
func (s *Server) speakReply(lc *liveConn, st *audioStream, agentID, text string) {
	defer lc.audioWG.Done()
	defer lc.dropAudio(st)
	defer st.stop()
	defer func() {
		select {
		case <-st.done:
		case <-lc.cw.done:
			st.halt("")
		}
	}()
	opts := s.opts.ReplyAudio
	fields := map[string]any{"deviceId": lc.deviceID, "runId": st.runID, "agent": agentID, "model": opts.Model}
	fail := func(code, reason string) {
		fields["code"], fields["error"] = code, reason
		logger.WarnCF("device", "Voice reply not spoken", fields)
		if !st.awaitTurn() {
			return // stopped: whoever stopped it sent what ends it
		}
		if _, _, t := st.halt(code); t != nil {
			lc.cw.send(gatewayproto.NewEvent(gatewayproto.EventAudio, *t, nil))
		}
	}
	if problem := s.speaker.ReplyAudioProblem(opts.Model); problem != "" {
		fail(audioErrUnavailable, problem)
		return
	}
	spoken, err := s.speaker.SpeakReply(st.ctx, agentID, st.scope, opts.Model, opts.Voice, fitSpeech(text, opts.MaxSeconds))
	if st.ctx.Err() != nil {
		return
	}
	if err != nil {
		fail(audioErrFailed, err.Error())
		return
	}
	pcm, err := resamplePCM(spoken.PCM, spoken.SampleRate, spoken.Channels, replyAudioRate)
	if err != nil {
		fail(audioErrFailed, err.Error())
		return
	}
	if limit := opts.MaxSeconds * audioBytesPerSecond; opts.MaxSeconds > 0 && len(pcm) > limit {
		pcm = pcm[:limit]
	}
	if len(pcm) == 0 {
		fail(audioErrFailed, "the model returned no audio")
		return
	}
	if st.awaitTurn() {
		s.sendPaced(lc, st, pcm)
	}
}

// audioDuration is how long n bytes of the audio sent play for.
func audioDuration(n int) time.Duration {
	return time.Duration(n) * time.Second / audioBytesPerSecond
}

// sendPaced sends pcm as audio events of audioChunkBytes, the last marked
// final, paced to playing time: a chunk goes when the audio handed over
// before it, played from when the device was last idle, would leave no
// more than audioLead still to play once it arrives. So the first second
// goes at once and then one chunk per chunk duration, measured from the
// connection's playhead (lc.audioPlayhead: when what was sent ends
// playing), so waits do not add up into drift and a stream that follows
// another continues it without a second head start. A chunk waits for the
// writer rather than filling the connection's queue (connWriter.sendAudio).
func (s *Server) sendPaced(lc *liveConn, st *audioStream, pcm []byte) {
	clk := s.clk()
	for off, seq := 0, uint64(1); off < len(pcm); seq++ {
		end := min(off+audioChunkBytes, len(pcm))
		d := audioDuration(end - off)
		lc.mu.Lock()
		playhead := lc.audioPlayhead
		lc.mu.Unlock()
		if wait := clk.Until(playhead.Add(d - audioLead)); wait > 0 {
			timer := clk.NewTimer(wait)
			select {
			case <-timer.C():
			case <-st.ctx.Done():
				timer.Stop()
				return
			}
		}
		payload := gatewayproto.AudioPayload{
			RunID: st.runID, Seq: seq, Format: gatewayproto.AudioFormatPCMS16LE, SampleRate: replyAudioRate,
			Data: base64.StdEncoding.EncodeToString(pcm[off:end]), Final: end == len(pcm),
		}
		st.handingOver()
		if !lc.cw.sendAudio(st.ctx, audioFrame{stream: st, payload: payload}) {
			return
		}
		now := clk.Now()
		lc.mu.Lock()
		lc.audioPlayhead = later(lc.audioPlayhead, now).Add(d)
		lc.mu.Unlock()
		off = end
	}
}

// later is the later of a and b.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
