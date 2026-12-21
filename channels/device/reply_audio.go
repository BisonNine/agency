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

// audioStream is one run's voice reply on a connection, from its chat final
// event until its last audio event is written or it is stopped.
type audioStream struct {
	runID string
	scope string
	ctx   context.Context
	stop  context.CancelFunc

	mu sync.Mutex
	// halted: nothing more of the stream is written, because its final
	// event was claimed by the writer, or it was stopped. written is the
	// seq of the last audio event the writer claimed.
	halted  bool
	written uint64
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
	st.halted = final
	return true
}

// halt stops the stream and cancels its synthesis and pacing; stopped is
// false when it had already halted (its final event claimed by the writer,
// or stopped before). With a code, a stream it stops gets end: the event
// that ends it (final, no data, that error), numbered after the last one
// written.
func (st *audioStream) halt(code string) (stopped bool, end *gatewayproto.AudioPayload) {
	st.mu.Lock()
	defer st.mu.Unlock()
	defer st.stop()
	if st.halted {
		return false, nil
	}
	st.halted = true
	if code == "" {
		return true, nil
	}
	return true, &gatewayproto.AudioPayload{
		RunID: st.runID, Seq: st.written + 1, Format: gatewayproto.AudioFormatPCMS16LE,
		SampleRate: replyAudioRate, Final: true, Error: code,
	}
}

// audioFrame is one audio chunk waiting for the writer.
type audioFrame struct {
	stream  *audioStream
	payload gatewayproto.AudioPayload
}

// openAudio registers the voice reply of run runID in scope and counts its
// goroutine; nil once the connection has closed.
func (lc *liveConn) openAudio(runID, scope string) *audioStream {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.audioClosed {
		return nil
	}
	ctx, stop := context.WithCancel(context.Background())
	st := &audioStream{runID: runID, scope: scope, ctx: ctx, stop: stop}
	if lc.audio == nil {
		lc.audio = map[*audioStream]struct{}{}
	}
	lc.audio[st] = struct{}{}
	lc.audioWG.Add(1)
	return st
}

// dropAudio forgets a stream whose goroutine has finished.
func (lc *liveConn) dropAudio(st *audioStream) {
	lc.mu.Lock()
	delete(lc.audio, st)
	lc.mu.Unlock()
}

// streams returns the connection's voice replies that match keep.
func (lc *liveConn) streams(keep func(*audioStream) bool) []*audioStream {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	var out []*audioStream
	for st := range lc.audio {
		if keep(st) {
			out = append(out, st)
		}
	}
	return out
}

// silenceAudio stops, without another event, the voice replies the client
// asked to stop: of run runID in scope, or with no runID every one in scope.
// It returns the runs whose audio it stopped. The writer sends nothing of
// them from now on, so audio already waiting is dropped too.
func (lc *liveConn) silenceAudio(scope, runID string) []string {
	var ids []string
	for _, st := range lc.streams(func(st *audioStream) bool {
		return st.scope == scope && (runID == "" || st.runID == runID)
	}) {
		if stopped, _ := st.halt(""); stopped {
			ids = append(ids, st.runID)
		}
	}
	slices.Sort(ids)
	return ids
}

// interruptAudio ends every voice reply still going out with the
// interrupted event, queued behind what is already queued, and reports
// whether there was any.
func (lc *liveConn) interruptAudio() bool {
	sent := false
	for _, st := range lc.streams(func(*audioStream) bool { return true }) {
		if _, t := st.halt(audioErrInterrupted); t != nil {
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

// speakReply synthesizes the reply text of run st for agentID, then sends
// it paced. Run as the stream's goroutine.
func (s *Server) speakReply(lc *liveConn, st *audioStream, agentID, text string) {
	defer lc.audioWG.Done()
	defer lc.dropAudio(st)
	defer st.stop()
	opts := s.opts.ReplyAudio
	fields := map[string]any{"deviceId": lc.deviceID, "runId": st.runID, "agent": agentID, "model": opts.Model}
	fail := func(code, reason string) {
		fields["code"], fields["error"] = code, reason
		logger.WarnCF("device", "Voice reply not spoken", fields)
		if _, t := st.halt(code); t != nil {
			lc.cw.send(gatewayproto.NewEvent(gatewayproto.EventAudio, *t, nil))
		}
	}
	if problem := s.speaker.ReplyAudioProblem(opts.Model); problem != "" {
		fail(audioErrUnavailable, problem)
		return
	}
	spoken, err := s.speaker.SpeakReply(st.ctx, agentID, st.scope, opts.Model, opts.Voice, fitSpeech(text, opts.MaxSeconds))
	if st.ctx.Err() != nil {
		return // stopped: whoever stopped it sent what ends it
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
	s.sendPaced(lc, st, pcm)
}

// audioDuration is how long n bytes of the audio sent play for.
func audioDuration(n int) time.Duration {
	return time.Duration(n) * time.Second / audioBytesPerSecond
}

// sendPaced sends pcm as audio events of audioChunkBytes, the last marked
// final, paced to playing time: the chunks of the first audioLead go at once,
// and each later one when the audio sent would otherwise run more than
// audioLead ahead of the time since the first chunk went (measured on the
// server's clock from that moment, so waits do not add up into drift). A
// chunk waits for the writer rather than filling the connection's queue
// (connWriter.sendAudio).
func (s *Server) sendPaced(lc *liveConn, st *audioStream, pcm []byte) {
	clk := s.clk()
	var start time.Time
	for off, seq := 0, uint64(1); off < len(pcm); seq++ {
		end := min(off+audioChunkBytes, len(pcm))
		if seq > 1 {
			if wait := clk.Until(start.Add(audioDuration(end) - audioLead)); wait > 0 {
				timer := clk.NewTimer(wait)
				select {
				case <-timer.C():
				case <-st.ctx.Done():
					timer.Stop()
					return
				}
			}
		}
		payload := gatewayproto.AudioPayload{
			RunID: st.runID, Seq: seq, Format: gatewayproto.AudioFormatPCMS16LE, SampleRate: replyAudioRate,
			Data: base64.StdEncoding.EncodeToString(pcm[off:end]), Final: end == len(pcm),
		}
		if !lc.cw.sendAudio(st.ctx, audioFrame{stream: st, payload: payload}) {
			return
		}
		if seq == 1 {
			start = clk.Now()
		}
		off = end
	}
}
