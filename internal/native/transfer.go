package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const transferWorkers = 4

type temporaryFailure struct{ error }

func transportStatus(source string, code int) error {
	err := fmt.Errorf("%s HTTP %d", source, code)
	if code == 408 || code == 429 || code >= 500 && code <= 599 {
		return temporaryFailure{err}
	}
	return err
}

func retryable(err error) bool {
	var temporary temporaryFailure
	return errors.As(err, &temporary) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, msNetwork) || errors.Is(err, context.DeadlineExceeded)
}

func waitRetry(ctx context.Context, attempt int) error {
	timer := time.NewTimer((250 * time.Millisecond) << attempt)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Reserve bandwidth across all active files and jobs. Never hold the service
// mutex while sleeping. A changed limit applies to the next block.
type bandwidth struct {
	mu    sync.Mutex
	next  time.Time
	speed float64
}

func (b *bandwidth) wait(ctx context.Context, n int, speed float64) error {
	if speed <= 0 {
		return nil
	}
	b.mu.Lock()
	now := time.Now()
	if b.next.Before(now) || speed != b.speed {
		b.next = now
		b.speed = speed
	}
	b.next = b.next.Add(time.Duration(float64(n) * 8000 / speed))
	delay := time.Until(b.next)
	b.mu.Unlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Jobs share a global slot pool. Workers touch distinct private partials.
// Cancellation joins every worker before validation, publication or unlock.
func (s *Service) fetchMembers(ctx context.Context, d *download, root *os.Root, o modelOrigin, rev, folder string, files []file, skipConfig bool) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var next atomic.Int64
	for range min(transferWorkers, len(files)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := len(files) - int(next.Add(1))
				if i < 0 {
					return
				}
				if skipConfig && files[i].Name == "config.json" {
					continue
				}
				if err := s.transferMember(ctx, d, root, o, rev, folder, files[i]); err != nil {
					cancel(err)
					return
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (s *Service) transferMember(ctx context.Context, d *download, root *os.Root, o modelOrigin, rev, folder string, meta file) error {
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			s.mu.Lock()
			d.retries++
			s.mu.Unlock()
			if e := waitRetry(ctx, attempt-1); e != nil {
				return e
			}
		}
		if attempt == 2 && o.mirror != "" {
			// Use only this job's exact resolve path and original digest. Never ask
			// the alternate endpoint for HEAD or transfer the original credentials.
			o.endpoint, o.token = o.mirror, ""
			s.mu.Lock()
			d.switched = true
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s.transfers <- struct{}{}:
		}
		e := s.fetchFile(ctx, d, root, o.endpoint, o.token, rev, folder, meta)
		<-s.transfers
		if e == nil || ctx.Err() != nil || attempt == 3 || !retryable(e) {
			return e
		}
	}
}

func validHubEndpoint(endpoint string) bool {
	if endpoint == "" {
		return true
	}
	r, e := http.NewRequest("GET", endpoint, nil)
	if e != nil {
		return false
	}
	u := r.URL
	return u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))
}
