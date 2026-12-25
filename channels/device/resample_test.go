/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// tonePCM is seconds of a sine at freq Hz and amplitude amp (of full
// scale), mono 16-bit little-endian at rate.
func tonePCM(rate int, freq, amp, seconds float64) []byte {
	n := int(float64(rate) * seconds)
	out := make([]byte, 0, 2*n)
	for i := range n {
		v := amp * 32767 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))
		out = binary.LittleEndian.AppendUint16(out, uint16(clip16(v)))
	}
	return out
}

func samples(pcm []byte) []float64 {
	out := make([]float64, len(pcm)/2)
	for i := range out {
		out[i] = float64(int16(binary.LittleEndian.Uint16(pcm[2*i:])))
	}
	return out
}

// rms is the root mean square of s, skipping skip samples at each end (the
// filter's ramp in and out of the silence around the input).
func rms(s []float64, skip int) float64 {
	s = s[skip : len(s)-skip]
	var sum float64
	for _, v := range s {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(s)))
}

// goertzelAmp is the amplitude of the component of s at freq Hz (rate
// rate), skipping skip samples at each end.
func goertzelAmp(s []float64, rate int, freq float64, skip int) float64 {
	s = s[skip : len(s)-skip]
	w := 2 * math.Pi * freq / float64(rate)
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range s {
		s0 := v + c*s1 - s2
		s2, s1 = s1, s0
	}
	power := s1*s1 + s2*s2 - c*s1*s2
	return 2 * math.Sqrt(math.Max(power, 0)) / float64(len(s))
}

func mustResample(t *testing.T, pcm []byte, inRate, channels, outRate int) []byte {
	t.Helper()
	out, err := resamplePCM(pcm, inRate, channels, outRate)
	if err != nil {
		t.Fatalf("resample %d→%d: %v", inRate, outRate, err)
	}
	return out
}

func TestResample_LengthRatio(t *testing.T) {
	for _, in := range []int{8000, 11025, 16000, 22050, 24000, 32000, 44100, 48000} {
		pcm := tonePCM(in, 440, 0.5, 1.37)
		out := mustResample(t, pcm, in, 1, 16000)
		inN := len(pcm) / 2
		want := int(math.Ceil(float64(inN) * 16000 / float64(in)))
		if got := len(out) / 2; got != want {
			t.Errorf("%d Hz: %d samples in gave %d out, want %d", in, inN, got, want)
		}
	}
}

func TestResample_RefusesRates(t *testing.T) {
	for _, in := range []int{0, 7999, 48001, 96000} {
		if _, err := resamplePCM(make([]byte, 100), in, 1, 16000); err == nil {
			t.Errorf("rate %d accepted", in)
		}
	}
	if _, err := resamplePCM(make([]byte, 100), 24000, 0, 16000); err == nil {
		t.Error("0 channels accepted")
	}
}

// A 1 kHz tone keeps its frequency and level, from every common rate.
func TestResample_TonePassesUnchanged(t *testing.T) {
	for _, in := range []int{8000, 11025, 22050, 24000, 44100, 48000} {
		out := samples(mustResample(t, tonePCM(in, 1000, 0.5, 1), in, 1, 16000))
		const skip = 400
		want := 0.5 * 32767
		if got := goertzelAmp(out, 16000, 1000, skip); math.Abs(got-want)/want > 0.01 {
			t.Errorf("%d Hz: 1 kHz amplitude %.1f, want %.1f ±1%%", in, got, want)
		}
		// Nearly all the energy is at 1 kHz: nothing else crept in.
		total := rms(out, skip) * math.Sqrt2
		if math.Abs(total-want)/want > 0.01 {
			t.Errorf("%d Hz: level %.1f, want %.1f ±1%%", in, total, want)
		}
		for _, f := range []float64{900, 1100, 2000, 3000} {
			if a := goertzelAmp(out, 16000, f, skip); a > want*0.001 {
				t.Errorf("%d Hz: %.0f Hz component %.2f, want under %.2f", in, f, a, want*0.001)
			}
		}
	}
}

// A tone above the output's Nyquist frequency (8 kHz) is filtered out, not
// folded back into the audible band.
func TestResample_AliasRejected(t *testing.T) {
	cases := []struct {
		in   int
		tone float64
	}{
		{24000, 10000}, {24000, 9000}, {22050, 9500}, {44100, 12000}, {48000, 20000},
	}
	for _, c := range cases {
		pcm := tonePCM(c.in, c.tone, 0.9, 1)
		out := samples(mustResample(t, pcm, c.in, 1, 16000))
		inLevel := rms(samples(pcm), 0)
		outLevel := rms(out, 400)
		if db := 20 * math.Log10(outLevel/inLevel); db > -60 {
			t.Errorf("%d Hz input, %.0f Hz tone: attenuated only %.1f dB, want at least 60", c.in, c.tone, -db)
		}
	}
}

func TestResample_DCAndSilence(t *testing.T) {
	dc := make([]byte, 0, 48000)
	for range 24000 {
		dc = binary.LittleEndian.AppendUint16(dc, uint16(int16(12345)))
	}
	out := samples(mustResample(t, dc, 24000, 1, 16000))
	for i, v := range out[200 : len(out)-200] {
		if v != 12345 {
			t.Fatalf("DC sample %d = %v, want 12345", i+200, v)
		}
	}
	silent := mustResample(t, make([]byte, 44100), 22050, 1, 16000)
	for i, v := range samples(silent) {
		if v != 0 {
			t.Fatalf("silence sample %d = %v", i, v)
		}
	}
}

// Feeding the input in blocks of any size, odd byte counts included, gives
// exactly the output of one call: no clicks or gaps at the boundaries.
func TestResample_BlocksMatchWhole(t *testing.T) {
	pcm := tonePCM(22050, 700, 0.6, 0.8)
	whole := mustResample(t, pcm, 22050, 1, 16000)
	for _, block := range []int{1, 3, 777, 4096, 10001} {
		r, err := newResampler(22050, 1, 16000)
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		for off := 0; off < len(pcm); off += block {
			got = append(got, r.Write(pcm[off:min(off+block, len(pcm))])...)
		}
		got = append(got, r.Flush()...)
		if !bytes.Equal(got, whole) {
			t.Errorf("blocks of %d bytes: output differs from the whole-buffer output (%d vs %d bytes)", block, len(got), len(whole))
		}
	}
	// And the output itself has no jump bigger than the tone's own slope.
	s := samples(whole)
	maxStep := 0.6 * 32767 * 2 * math.Pi * 700 / 16000 * 1.05
	for i := 300; i < len(s)-300; i++ {
		if d := math.Abs(s[i] - s[i-1]); d > maxStep {
			t.Fatalf("step of %.0f at sample %d, more than the tone's %.0f", d, i, maxStep)
		}
	}
}

func TestResample_StereoDownmix(t *testing.T) {
	left := tonePCM(24000, 1000, 0.5, 0.5)
	interleave := func(invertRight bool) []byte {
		out := make([]byte, 0, 2*len(left))
		for i := 0; i < len(left); i += 2 {
			l := int16(binary.LittleEndian.Uint16(left[i:]))
			r := l
			if invertRight {
				r = -l
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(l))
			out = binary.LittleEndian.AppendUint16(out, uint16(r))
		}
		return out
	}
	same := mustResample(t, interleave(false), 24000, 2, 16000)
	if mono := mustResample(t, left, 24000, 1, 16000); !bytes.Equal(same, mono) {
		t.Error("identical channels did not mix to the mono result")
	}
	for i, v := range samples(mustResample(t, interleave(true), 24000, 2, 16000)) {
		if v != 0 {
			t.Fatalf("opposite channels sample %d = %v, want silence", i, v)
		}
	}
	// Same rate: channels are only mixed.
	if got := mustResample(t, interleave(false), 16000, 2, 16000); !bytes.Equal(got, left) {
		t.Error("16 kHz stereo did not mix to its left channel")
	}
}

// A full-scale square wave rings past full scale in the filter (Gibbs);
// the output is clipped there, never wrapped to the other sign.
func TestResample_Clips(t *testing.T) {
	const half = 120 // input samples per half period
	pcm := make([]byte, 0, 48000)
	for i := range 24000 {
		v := int16(math.MaxInt16)
		if (i/half)%2 == 1 {
			v = math.MinInt16
		}
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(v))
	}
	s := samples(mustResample(t, pcm, 24000, 1, 16000))
	sawMax := false
	for j := 10; j < len(s)-10; j++ {
		pos := float64(j) * 1.5 // the output sample's time in input samples
		phase := math.Mod(pos, half)
		if phase < 4 || phase > half-4 {
			continue // at an edge
		}
		positive := int(pos/half)%2 == 0
		if positive && s[j] < 0 || !positive && s[j] > 0 {
			t.Fatalf("sample %d is %v, the wrong sign: wrapped", j, s[j])
		}
		if s[j] == math.MaxInt16 {
			sawMax = true
		}
	}
	if !sawMax {
		t.Error("no sample reached full scale; the overshoot was not clipped")
	}
}
