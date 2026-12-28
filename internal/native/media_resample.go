package native

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
)

// Convert PCM for models which enforce a fixed input rate. Cache a small
// polyphase windowed-sinc kernel per conversion, including the low-pass
// filter before downsampling. Never resample the original library file.
func (w mediaWave) convertPCM(ctx context.Context, rate, channels, limit int) (mediaWave, error) {
	if channels != 1 && channels != 2 || rate < 8000 || rate > 192000 || w.rate < 1 || w.channels < 1 ||
		len(w.pcm) < 2*w.channels {
		return mediaWave{}, errors.New("不支持的音频采样规格")
	}
	n := len(w.pcm) / (2 * w.channels)
	count := max(1, int(math.Round(float64(n)*float64(rate)/float64(w.rate))))
	if count > (limit-44)/(2*channels) {
		return mediaWave{}, errors.New("音频过长，重采样后超出音轨大小限制，请先裁剪")
	}
	if w.rate == rate && w.channels == channels {
		return w, nil
	}
	out := mediaWave{rate, channels, make([]byte, 2*channels*count)}
	sample := func(i, c int) float64 {
		index := i * 2 * w.channels
		if channels == 1 && w.channels > 1 {
			sum := 0
			for j := range w.channels {
				sum += int(int16(binary.LittleEndian.Uint16(w.pcm[index+j*2:])))
			}
			return float64(sum) / float64(w.channels)
		}
		return float64(int16(binary.LittleEndian.Uint16(w.pcm[index+2*min(c, w.channels-1):])))
	}
	const phases = 256
	cutoff := min(1.0, float64(rate)/float64(w.rate))
	radius := min(128, int(math.Ceil(16/cutoff)))
	var coeff [phases][]float64
	kernel := func(phase int) []float64 {
		if coeff[phase] != nil {
			return coeff[phase]
		}
		row := make([]float64, radius*2)
		sum := 0.0
		for j := range row {
			x := float64(j+1-radius) - float64(phase)/phases
			u := math.Pi * x * cutoff
			h := cutoff
			if u != 0 {
				h *= math.Sin(u) / u
			}
			row[j] = h * (.5 + .5*math.Cos(math.Pi*x/float64(radius)))
			sum += row[j]
		}
		for j := range row {
			row[j] /= sum
		}
		coeff[phase] = row
		return row
	}
	for i := range count {
		if i%4096 == 0 && ctx.Err() != nil {
			return mediaWave{}, ctx.Err()
		}
		position := int64(i) * int64(w.rate)
		lo := int(position / int64(rate))
		phase := int(position%int64(rate)) * phases / rate
		for c := range channels {
			var v float64
			if w.rate == rate {
				v = sample(lo, c)
			} else {
				for j, weight := range kernel(phase) {
					x := min(max(0, lo+j+1-radius), n-1)
					v += weight * sample(x, c)
				}
			}
			value := int16(max(-32768, min(32767, math.Round(v))))
			binary.LittleEndian.PutUint16(out.pcm[(i*channels+c)*2:], uint16(value))
		}
	}
	return out, nil
}
