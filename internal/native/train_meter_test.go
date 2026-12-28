package native

import (
	"bufio"
	"strings"
	"testing"
	"time"
)

func TestTrainingTransferMeter(t *testing.T) {
	bar := "token=private  33%|██      | 1.50GiB/4.50GiB [00:12<00:06, 512MiB/s]"
	m := trainingMeter(bar)
	if num(m, "bytes_done") != 1536<<20 || num(m, "bytes_total") != 4608<<20 || m["eta_seconds"] != float64(6) ||
		strings.Contains(encode(m), "private") {
		t.Fatal(m)
	}
	if v := trainingMeter("checkpoint:  22%|          | 1.00G/4.50G [00:01<00:04, 1.00GB/s]"); num(
		v,
		"bytes_done",
	) != 1000000000 ||
		v["eta_seconds"] != float64(4) {
		t.Fatal(v)
	}
	if trainingMeter("train| 12/44 [00:01<00:50, 3it/s]") != nil || trainingMeter("foo| 43G/1G [00:02, 3.4MB/s]") != nil {
		t.Fatal("unexpected meter")
	}
	scan := bufio.NewScanner(strings.NewReader(bar + "\r" + bar + "\r\nBQ_EVENT {}\n"))
	scan.Split(splitTrainingLines)
	lines := []string{}
	for scan.Scan() {
		if scan.Text() != "" {
			lines = append(lines, scan.Text())
		}
	}
	if len(lines) != 3 || lines[2] != "BQ_EVENT {}" {
		t.Fatal(lines)
	}
}
func TestTrainingResumeRate(t *testing.T) {
	start := time.Now()
	j := &trainingJob{
		trainingStart: start,
		started:       start.Unix() - 30,
		details:       M{"initial_step": 100, "total_steps": 250},
	}
	j.measureRate(start, 100)
	if j.details["steps_per_second"] != nil {
		t.Fatal("made-up rate")
	}
	j.measureRate(start.Add(10*time.Second), 120)
	if j.details["eta_seconds"] != float64(65) || j.details["steps_per_second"] != float64(2) ||
		num(j.details, "elapsed_seconds") != 40 {
		t.Fatal(j.details)
	}
}
