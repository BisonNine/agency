/******************************************************************************
 * Copyright (c) 2026 Bison9 Software                                         *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"encoding/binary"
	"fmt"
	"math"
)

// The band-limiting filter of the resampler: a Kaiser-windowed sinc with
// resampleZeros zero crossings on each side, its cutoff at resampleRolloff
// of the lower of the two Nyquist frequencies. Its values are read from a
// table of kernelTableRes points per zero crossing, linearly interpolated,
// so any ratio of rates costs the same.
const (
	resampleZeros   = 24
	resampleRolloff = 0.9
	kaiserBeta      = 8.0
	kernelTableRes  = 512
	// minResampleRate and maxResampleRate bound the input rates accepted.
	minResampleRate = 8000
	maxResampleRate = 48000
)

// kernelTable holds the filter at u zero crossings from its centre, u from 0
// to resampleZeros, in steps of 1/kernelTableRes (one extra point closes
// the last interval).
var kernelTable = buildKernelTable()

func buildKernelTable() []float64 {
	n := resampleZeros*kernelTableRes + 2
	t := make([]float64, n)
	i0Beta := besselI0(kaiserBeta)
	for i := range t {
		u := float64(i) / kernelTableRes
		if u >= resampleZeros {
			continue
		}
		r := u / resampleZeros
		w := besselI0(kaiserBeta*math.Sqrt(1-r*r)) / i0Beta
		s := 1.0
		if u != 0 {
			s = math.Sin(math.Pi*u) / (math.Pi * u)
		}
		t[i] = s * w
	}
	return t
}

// besselI0 is the modified Bessel function of the first kind, order 0, by
// its power series (which converges fast for the arguments used here).
func besselI0(x float64) float64 {
	sum, term := 1.0, 1.0
	q := x * x / 4
	for k := 1; k < 50; k++ {
		term *= q / float64(k*k)
		sum += term
		if term < sum*1e-17 {
			break
		}
	}
	return sum
}

// kernel is the filter's value u zero crossings from its centre (u ≥ 0).
func kernel(u float64) float64 {
	if u >= resampleZeros {
		return 0
	}
	x := u * kernelTableRes
	i := int(x)
	frac := x - float64(i)
	return kernelTable[i] + frac*(kernelTable[i+1]-kernelTable[i])
}

// resampler turns 16-bit signed little-endian PCM at one rate, mono or
// interleaved channels, into mono PCM at another, in blocks: Write takes
// input as it comes and returns the output it completes, Flush the rest.
// The output does not depend on how the input was split. Channels are
// averaged; each output sample is the windowed-sinc interpolation of the
// input at its time, normalized so the weights sum to one (DC passes
// unchanged), rounded and clipped to 16 bits. Before the first input
// sample and after the last the input is taken as silence.
type resampler struct {
	inRate, outRate, channels int
	// fc is the cutoff as a fraction of the input Nyquist frequency;
	// halfWidth is the filter's reach on each side, in input samples.
	fc, halfWidth float64
	hist          []float64 // input samples from absolute index base on
	base          int64
	total         int64 // input samples received
	next          int64 // index of the next output sample
	partial       []byte
}

// newResampler returns a resampler from inRate (minResampleRate to
// maxResampleRate) with channels interleaved channels to mono at outRate.
func newResampler(inRate, channels, outRate int) (*resampler, error) {
	if inRate < minResampleRate || inRate > maxResampleRate {
		return nil, fmt.Errorf("sample rate %d Hz is outside %d to %d Hz", inRate, minResampleRate, maxResampleRate)
	}
	if channels < 1 || channels > 8 {
		return nil, fmt.Errorf("%d channels is not supported", channels)
	}
	if outRate <= 0 {
		return nil, fmt.Errorf("output rate %d Hz is not valid", outRate)
	}
	fc := resampleRolloff
	if outRate < inRate {
		fc = resampleRolloff * float64(outRate) / float64(inRate)
	}
	return &resampler{
		inRate: inRate, outRate: outRate, channels: channels,
		fc: fc, halfWidth: resampleZeros / fc,
	}, nil
}

// Write adds input PCM (any number of bytes; an incomplete frame waits for
// the next call) and returns the output samples it completes.
func (r *resampler) Write(pcm []byte) []byte {
	r.decode(pcm)
	if r.inRate == r.outRate {
		return r.drainSame()
	}
	return r.produce(false)
}

// Flush returns the output samples still owed for the input written: as
// many as the input's duration at the output rate (rounded up).
func (r *resampler) Flush() []byte {
	if r.inRate == r.outRate {
		return r.drainSame()
	}
	return r.produce(true)
}

// decode appends pcm's whole frames to hist as mono samples.
func (r *resampler) decode(pcm []byte) {
	frame := 2 * r.channels
	if len(r.partial) > 0 {
		pcm = append(r.partial, pcm...)
		r.partial = nil
	}
	n := len(pcm) / frame
	for i := range n {
		var sum float64
		for c := range r.channels {
			off := i*frame + 2*c
			sum += float64(int16(binary.LittleEndian.Uint16(pcm[off:]))) //nolint:gosec // the bits of a signed sample
		}
		r.hist = append(r.hist, sum/float64(r.channels))
	}
	r.total += int64(n)
	if rest := pcm[n*frame:]; len(rest) > 0 {
		r.partial = append([]byte(nil), rest...)
	}
}

// drainSame returns the buffered samples unfiltered (the rates are equal;
// only the channels were mixed).
func (r *resampler) drainSame() []byte {
	out := make([]byte, 0, 2*len(r.hist))
	for _, v := range r.hist {
		out = binary.LittleEndian.AppendUint16(out, uint16(clip16(v))) //nolint:gosec // the bits of a signed sample
	}
	r.base += int64(len(r.hist))
	r.next = r.base
	r.hist = r.hist[:0]
	return out
}

// position is output sample n's time, in input samples.
func (r *resampler) position(n int64) float64 {
	return float64(n) * float64(r.inRate) / float64(r.outRate)
}

// produce computes the output samples whose filter window the input
// received covers; with final, every sample owed for the whole input, the
// input past its end taken as silence.
func (r *resampler) produce(final bool) []byte {
	var out []byte
	owed := int64(-1)
	if final {
		owed = (r.total*int64(r.outRate) + int64(r.inRate) - 1) / int64(r.inRate)
	}
	for {
		t := r.position(r.next)
		if final {
			if r.next >= owed {
				break
			}
		} else if int64(math.Floor(t+r.halfWidth)) >= r.total {
			break
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(clip16(r.sample(t)))) //nolint:gosec // the bits of a signed sample
		r.next++
	}
	// Keep only the input the next output sample still reaches.
	if keep := int64(math.Ceil(r.position(r.next)-r.halfWidth)) - r.base; keep > 0 {
		keep = min(keep, int64(len(r.hist)))
		r.hist = r.hist[:copy(r.hist, r.hist[keep:])]
		r.base += keep
	}
	return out
}

// sample is the filtered input at time t (in input samples).
func (r *resampler) sample(t float64) float64 {
	lo := int64(math.Ceil(t - r.halfWidth))
	hi := int64(math.Floor(t + r.halfWidth))
	var acc, wsum float64
	for k := lo; k <= hi; k++ {
		w := kernel(math.Abs(t-float64(k)) * r.fc)
		wsum += w
		if k >= r.base && k < r.total {
			acc += r.hist[k-r.base] * w
		}
	}
	if wsum == 0 {
		return 0
	}
	return acc / wsum
}

// clip16 rounds v to the nearest 16-bit sample, clipping it to the range.
func clip16(v float64) int16 {
	v = math.Round(v)
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16
	case v < math.MinInt16:
		return math.MinInt16
	}
	return int16(v)
}

// resamplePCM converts whole 16-bit little-endian PCM at inRate with
// channels interleaved channels to mono at outRate.
func resamplePCM(pcm []byte, inRate, channels, outRate int) ([]byte, error) {
	r, err := newResampler(inRate, channels, outRate)
	if err != nil {
		return nil, err
	}
	out := r.Write(pcm)
	return append(out, r.Flush()...), nil
}
