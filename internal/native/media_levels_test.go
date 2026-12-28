package native

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func TestAudioLevelTools(t *testing.T) {
	s := testService(t)
	const rate = 48000
	wave := mediaWave{rate, 1, make([]byte, rate*2)}
	for i := range rate {
		sample := int16(math.Round(16384 * math.Sin(2*math.Pi*997*float64(i)/rate)))
		binary.LittleEndian.PutUint16(wave.pcm[i*2:], uint16(sample))
	}
	stats, err := wave.levels(t.Context())
	if err != nil || math.Abs(mediaFloat(stats, "integrated_lufs", 0)+9.03) > .08 ||
		math.Abs(mediaFloat(stats, "true_peak_dbtp", 0)+6.02) > .08 {
		t.Fatal(stats, err)
	}
	pad := make([]byte, rate/5*2)
	raw := append(append(append([]byte{}, pad...), wave.pcm...), pad...)
	longer := mediaWave{rate, 1, raw}
	input := mediaResponse(t, s, "POST", audioAPI+"inputs?name=calibration.wav", longer.bytes())
	ref := M{"input_id": input["id"]}
	report := mediaResponse(t, s, "POST", audioAPI+"analyze", ref)
	if report["speech_start_s"] != .2 || report["speech_end_s"] != 1.2 {
		t.Fatal(report)
	}
	cfg := M{"source": ref, "start_s": .2, "end_s": 1.2, "normalize_lufs": -16, "sample_rate": 24000, "channels": 2}
	next := mediaResponse(t, s, "POST", audioAPI+"inputs/trim", cfg)
	stats = mediaResponse(t, s, "POST", audioAPI+"analyze", M{"input_id": next["id"]})
	if num(stats, "channels") != 2 || num(stats, "sample_rate") != 24000 ||
		math.Abs(mediaFloat(stats, "integrated_lufs", 0)+16) > .12 ||
		num(stats, "clipped_samples") != 0 {
		t.Fatal(stats)
	}
	cfg["normalize_lufs"] = 99
	mediaCall(t, s, "POST", audioAPI+"inputs/trim", cfg, 400)
	if before := mediaResponse(t, s, "POST", audioAPI+"analyze", ref); before["rms_dbfs"] != report["rms_dbfs"] {
		t.Fatal("changed source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := wave.convertPCM(ctx, 44100, 2, mediaSoundMax); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
