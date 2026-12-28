package native

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
)

// The desktop owns the entire process group. FileStore provides a private,
// single-host rendezvous without a Python launcher or a public control port.
type trainingRank struct {
	index, size int
	store       string
}

func (r trainingRank) environment() []string {
	if r.size <= 1 {
		return nil
	}
	env := []string{
		fmt.Sprintf("LOCAL_RANK=%d", r.index), fmt.Sprintf("RANK=%d", r.index),
		fmt.Sprintf("WORLD_SIZE=%d", r.size), fmt.Sprintf("LOCAL_WORLD_SIZE=%d", r.size),
		"BQTRAIN_DDP_STORE=" + r.store, "MASTER_ADDR=127.0.0.1", "OMP_NUM_THREADS=1", "MKL_NUM_THREADS=1",
	}
	switch runtime.GOOS {
	case "darwin":
		env = append(env, "GLOO_SOCKET_IFNAME=lo0")
	case "linux":
		env = append(env, "GLOO_SOCKET_IFNAME=lo", "NCCL_SOCKET_IFNAME==lo", "NCCL_IB_DISABLE=1")
	}
	return env
}

func (s *Service) runTrainingGroup(
	ctx context.Context,
	op string,
	payload M,
	started func(int, int),
	consume func(M) error,
) (M, error) {
	if op != "train" && op != "diffusion" || !distributedMode(str(payload, "parallel_mode")) {
		return s.runWorker(ctx, op, payload, func(pid int) { started(0, pid) }, consume)
	}
	size := num(payload, "world_size")
	if size < 2 || size > max(len(s.training.cards), cpuRankLimit()) {
		return nil, fmt.Errorf("无效的并行训练进程数 %d", size)
	}
	dir, err := os.MkdirTemp(s.root, ".ddp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var eventsMu sync.Mutex
	var result M
	for i := range size {
		wg.Go(func() {
			rank := trainingRank{index: i, size: size, store: join(dir, "store")}
			// Rank zero owns metrics and checkpoints. Each rank can additionally
			// publish an offload sample for its own device. Never trust a rank
			// number printed by a worker.
			events := func(event M) error {
				if consume == nil || i != 0 && event["event"] != "offload" {
					return nil
				}
				if event["event"] == "offload" {
					event["rank"] = i
				}
				eventsMu.Lock()
				defer eventsMu.Unlock()
				return consume(event)
			}
			out, e := s.runRank(ctx, op, payload, func(pid int) { started(i, pid) }, events, rank)
			if e != nil {
				cancel(fmt.Errorf("%s 进程 %d 退出：%w", strings.ToUpper(str(payload, "parallel_mode")), i, e))
				return
			}
			if i == 0 {
				result = out
			}
		})
	}
	wg.Wait()
	return result, context.Cause(ctx)
}

func cpuRankLimit() int { return min(8, runtime.NumCPU()) }
