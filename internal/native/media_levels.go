package native

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
)

type levelFilter struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func (f *levelFilter) apply(in float64) float64 {
	out := f.b0*in + f.z1
	f.z1 = f.b1*in - f.a1*out + f.z2
	f.z2 = f.b2*in - f.a2*out
	return out
}

// Bilinear transform of the two K-weighting stages. At 48 kHz these
// coefficients reproduce the filters in ITU-R BS.1770-5, Annex 1.
func weighting(rate int) (levelFilter, levelFilter) {
	k := math.Tan(math.Pi * 1681.974450955533 / float64(rate))
	q := .7071752369554196
	gain := math.Pow(10, 3.999843853973347/20)
	mid := math.Pow(gain, .4996667741545416)
	d := 1 + k/q + k*k
	shelf := levelFilter{
		b0: (gain + mid*k/q + k*k) / d,
		b1: 2 * (k*k - gain) / d,
		b2: (gain - mid*k/q + k*k) / d,
		a1: 2 * (k*k - 1) / d,
		a2: (1 - k/q + k*k) / d,
	}
	k = math.Tan(math.Pi * 38.13547087602444 / float64(rate))
	q = .5003270373238773
	d = 1 + k/q + k*k
	return shelf, levelFilter{b0: 1, b1: -2, b2: 1, a1: 2 * (k*k - 1) / d, a2: (1 - k/q + k*k) / d}
}
func gatedPower(blocks []float64) float64 {
	absolute := math.Pow(10, (-70+.691)/10)
	mean := func(threshold float64) float64 {
		var sum, count float64
		for _, v := range blocks {
			if v > threshold {
				sum += v
				count++
			}
		}
		if count == 0 {
			return 0
		}
		return sum / count
	}
	return mean(max(absolute, mean(absolute)/10))
}

// Fourfold, band-limited peak estimation. Coefficients are generated here
// rather than assuming that a peak must coincide with an input sample.
var peakPhases = func() (bank [3][16]float64) {
	for phase := range bank {
		var sum float64
		for j := range bank[phase] {
			x := float64(j-7) - float64(phase+1)/4
			w := math.Sin(math.Pi*x) / (math.Pi * x) * (.5 + .5*math.Cos(math.Pi*x/8))
			bank[phase][j] = w
			sum += w
		}
		for j := range bank[phase] {
			bank[phase][j] /= sum
		}
	}
	return bank
}()

func (w mediaWave) levels(ctx context.Context) (M, error) {
	info := w.analyze()
	if info["peak_dbfs"] == nil {
		return info, nil
	}
	frames := len(w.pcm) / 2 / w.channels
	hop := max(1, w.rate/10)
	windows := make([]float64, frames/hop+1)
	step := max(1, w.rate/50)
	env := make([]float64, (frames+step-1)/step)
	var peak float64
	// Mono or stereo has an unambiguous channel layout. PCM inputs with
	// >2 channels have no speaker mask here, so don't guess LFE placement.
	loud := w.channels <= 2 && w.rate >= 8000
	for channel := range w.channels {
		shelf, rlb := weighting(max(w.rate, 8000))
		var history [32]float64
		for i := 0; i < frames+8; i++ {
			if i%16384 == 0 && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var value float64
			if i < frames {
				value = float64(int16(binary.LittleEndian.Uint16(w.pcm[(i*w.channels+channel)*2:]))) / 32768
				peak = max(peak, math.Abs(value))
				env[i/step] += value * value
				if loud {
					v := rlb.apply(shelf.apply(value))
					windows[i/hop] += v * v
				}
			}
			cursor := i % 16
			history[cursor], history[cursor+16] = value, value
			if i < 8 {
				continue
			}
			start := cursor + 1
			for _, kernel := range peakPhases {
				v := 0.
				for j, h := range kernel {
					v += h * history[start+j]
				}
				peak = max(peak, math.Abs(v))
			}
		}
	}
	if peak > 0 {
		info["true_peak_dbtp"] = 20 * math.Log10(peak)
	}
	if loud {
		blocks := []float64{}
		for i := 0; (i+4)*hop <= frames; i++ {
			power := (windows[i] + windows[i+1] + windows[i+2] + windows[i+3]) / float64(4*hop)
			blocks = append(blocks, power)
		}
		if power := gatedPower(blocks); power > 0 {
			info["integrated_lufs"] = -.691 + 10*math.Log10(power)
		}
	}
	maxPower := 0.
	for i, v := range env {
		env[i] = v / float64(w.channels*min(step, frames-i*step))
		maxPower = max(maxPower, env[i])
	}
	// A bounded energy gate locates non-silent edges for the crop UI. It
	// does not assert speech content or run an ASR model.
	gate := max(1e-6, maxPower*1e-4)
	start, end := len(env), -1
	for i, v := range env {
		if v >= gate {
			start = min(start, i)
			end = i
		}
	}
	if end >= start {
		info["speech_start_s"] = float64(start*step) / float64(w.rate)
		info["speech_end_s"] = float64(min(frames, (end+1)*step)) / float64(w.rate)
	}
	return info, nil
}

func (w *mediaWave) adjustLevels(ctx context.Context, m M) error {
	if m["sample_rate"] != nil || m["channels"] != nil {
		if err := visualRange(m, "sample_rate", 8000, 192000, true); err != nil {
			return err
		}
		if err := visualRange(m, "channels", 1, 2, true); err != nil {
			return err
		}
		next, err := w.convertPCM(
			ctx,
			int(mediaFloat(m, "sample_rate", float64(w.rate))),
			int(mediaFloat(m, "channels", float64(min(2, w.channels)))),
			mediaSoundMax,
		)
		if err != nil {
			return err
		}
		*w = next
	}
	if m["normalize_lufs"] != nil {
		if err := visualRange(m, "normalize_lufs", -40, -5, false); err != nil {
			return err
		}
		info, err := w.levels(ctx)
		if err != nil {
			return err
		}
		loud, ok := info["integrated_lufs"].(float64)
		if !ok {
			return errors.New("无法测量响度，请使用至少 0.4 秒的非静音单声道或立体声音频")
		}
		db := min(mediaFloat(m, "normalize_lufs", -16)-loud, -1-mediaFloat(info, "true_peak_dbtp", 0))
		mul := math.Pow(10, db/20)
		for i := 0; i < len(w.pcm); i += 2 {
			n := float64(int16(binary.LittleEndian.Uint16(w.pcm[i:])))
			binary.LittleEndian.PutUint16(w.pcm[i:], uint16(int16(max(-32768, min(32767, math.Round(n*mul))))))
		}
	}
	return nil
}
