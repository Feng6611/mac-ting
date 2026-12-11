package media

import "math"

// Frame-based dynamic gain, a Go port of the behaviour of FFmpeg's dynaudnorm
// (f=250 g=11 p=0.9 m=12 r=0.018 t=0.003) that the far-field evaluation was
// tuned with. Each 250 ms frame gets the largest gain that keeps its peak under
// the target and its RMS under the RMS target, soft-limited to the maximum
// gain. Frames whose peak is below the threshold are treated as silence: they do not
// ask for a gain of their own and hold the neighbouring gain. The per-frame gains then go through a minimum filter and a
// Gaussian smoothing over 11 frames, and the result is applied with a linear
// fade between neighbouring frames.
const (
	gainFrameMs    = 250
	gainFilterSize = 11
	gainPeakTarget = 0.9
	gainMax        = 12.0
	gainRMSTarget  = 0.018
	gainThreshold  = 0.003
)

// applyDynamicGain amplifies samples (16 kHz mono) in place.
func applyDynamicGain(samples []float32, rate int) {
	frameLen := rate * gainFrameMs / 1000
	if frameLen <= 0 || len(samples) == 0 {
		return
	}
	frames := (len(samples) + frameLen - 1) / frameLen
	raw := make([]float64, frames)
	for f := range raw {
		raw[f] = localGain(samples[f*frameLen : min(len(samples), (f+1)*frameLen)])
	}
	smooth := smoothGains(holdSilence(raw))
	prev := smooth[0]
	for f, target := range smooth {
		frame := samples[f*frameLen : min(len(samples), (f+1)*frameLen)]
		n := float64(len(frame))
		for i, s := range frame {
			g := prev + (target-prev)*float64(i)/n
			frame[i] = float32(float64(s) * g)
		}
		prev = target
	}
}

func localGain(frame []float32) float64 {
	var peakMag, sum float64
	for _, s := range frame {
		v := float64(s)
		peakMag = max(peakMag, v, -v)
		sum += v * v
	}
	if peakMag < gainThreshold {
		return math.NaN()
	}
	rms := math.Sqrt(sum / float64(len(frame)))
	g := min(gainPeakTarget/peakMag, gainRMSTarget/rms)
	const c = 0.8862269254527580136490837416705725913990
	return math.Erf(c*g/gainMax) * gainMax
}

// holdSilence replaces the NaN gains of silent frames with the nearest earlier
// valid gain (or the first valid one at the start), so pauses neither pull the
// smoothing toward 1 nor get a gain target of their own. A recording that is
// silent throughout keeps unity gain.
func holdSilence(raw []float64) []float64 {
	out := make([]float64, len(raw))
	last := math.NaN()
	for i, g := range raw {
		if !math.IsNaN(g) {
			last = g
		}
		out[i] = last
	}
	first := 1.0
	for _, g := range raw {
		if !math.IsNaN(g) {
			first = g
			break
		}
	}
	for i := range out {
		if math.IsNaN(out[i]) {
			out[i] = first
		}
	}
	return out
}

func smoothGains(raw []float64) []float64 {
	half := gainFilterSize / 2
	at := func(s []float64, i int) float64 { return s[max(0, min(len(s)-1, i))] }
	minimum := make([]float64, len(raw))
	for i := range raw {
		m := math.Inf(1)
		for k := -half; k <= half; k++ {
			m = min(m, at(raw, i+k))
		}
		minimum[i] = m
	}
	sigma := float64(half-1)/3 + 1.0/3
	weights := make([]float64, gainFilterSize)
	var total float64
	for k := range weights {
		d := float64(k - half)
		weights[k] = math.Exp(-d * d / (2 * sigma * sigma))
		total += weights[k]
	}
	out := make([]float64, len(raw))
	for i := range raw {
		var v float64
		for k, w := range weights {
			v += w * at(minimum, i+k-half)
		}
		out[i] = v / total
	}
	return out
}
