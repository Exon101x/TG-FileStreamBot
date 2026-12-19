package bot

import (
	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/metrics"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/celestix/gotgproto"
	"github.com/celestix/gotgproto/sessionMaker"
	"github.com/glebarez/sqlite"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
)

type Worker struct {
	ID     int
	Client *gotgproto.Client
	Self   *tg.User
	log    *zap.Logger

	mu           sync.RWMutex
	token        string
	unhealthy    bool
	failures     int
	reconnecting bool
	stopCh       chan struct{}
}

func (w *Worker) String() string {
	self := w.SelfUser()
	username := ""
	if self != nil {
		username = self.Username
	}
	return fmt.Sprintf("{Worker (%d|@%s)}", w.ID, username)
}

// GetClient returns the current Telegram client safely.
func (w *Worker) GetClient() *gotgproto.Client {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.Client
}

// SelfUser returns the current bot user safely.
func (w *Worker) SelfUser() *tg.User {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.Self
}

// IsHealthy reports whether the worker can take traffic.
func (w *Worker) IsHealthy() bool {
	if w == nil {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return !w.unhealthy
}

// Stop closes the worker client.
func (w *Worker) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	client := w.Client
	stopCh := w.stopCh
	w.stopCh = nil
	w.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	if client != nil {
		client.Stop()
	}
}

type BotWorkers struct {
	Bots     []*Worker
	starting int
	index    int
	mut      sync.Mutex
	log      *zap.Logger
}

var Workers *BotWorkers = &BotWorkers{
	log:  nil,
	Bots: make([]*Worker, 0),
}

func (w *BotWorkers) Init(log *zap.Logger) {
	w.log = log.Named("Workers")
}

func (w *BotWorkers) AddDefaultClient(client *gotgproto.Client, self *tg.User) {
	w.mut.Lock()
	if w.Bots == nil {
		w.Bots = make([]*Worker, 0)
	}
	w.starting++
	worker := &Worker{
		Client: client,
		ID:     w.starting,
		Self:   self,
		log:    w.log,
		stopCh: make(chan struct{}),
	}
	w.Bots = append(w.Bots, worker)
	w.mut.Unlock()
	w.setMetric(worker, true)
	if w.log != nil {
		w.log.Sugar().Info("Default bot loaded")
	}
}

func (w *BotWorkers) Add(ctx context.Context, token string, id int) error {
	client, err := startWorker(w.log, token, id)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		client.Stop()
		return ctx.Err()
	}
	w.mut.Lock()
	if ctx.Err() != nil {
		w.mut.Unlock()
		client.Stop()
		return ctx.Err()
	}
	if id > w.starting {
		w.starting = id
	}
	worker := &Worker{
		Client: client,
		ID:     id,
		Self:   client.Self,
		log:    w.log,
		token:  token,
		stopCh: make(chan struct{}),
	}
	w.Bots = append(w.Bots, worker)
	w.mut.Unlock()
	w.setMetric(worker, true)
	if w.log != nil {
		w.log.Sugar().Infof("Bot @%s loaded with ID %d", client.Self.Username, id)
	}
	return nil
}

func (w *BotWorkers) setMetric(worker *Worker, healthy bool) {
	if worker == nil || metrics.Default == nil {
		return
	}
	value := 0.0
	if healthy {
		value = 1.0
	}
	metrics.Default.WorkerHealthy.WithLabelValues(strconv.Itoa(worker.ID)).Set(value)
}

func (w *BotWorkers) logDebug(msg string, fields ...zap.Field) {
	if w != nil && w.log != nil {
		w.log.Debug(msg, fields...)
	}
}

// GetNextWorker returns the next healthy worker in round-robin order.
func GetNextWorker() *Worker {
	return Workers.next()
}

func (w *BotWorkers) next() *Worker {
	if w == nil {
		return nil
	}
	w.mut.Lock()
	defer w.mut.Unlock()
	n := len(w.Bots)
	if n == 0 {
		return nil
	}
	for i := 0; i < n; i++ {
		idx := (w.index + i) % n
		worker := w.Bots[idx]
		if worker != nil && worker.IsHealthy() {
			w.index = (idx + 1) % n
			w.logDebug("Using worker", zap.Int("worker_id", worker.ID))
			return worker
		}
	}
	return nil
}

// HasHealthyWorkers reports whether at least one worker is healthy.
func (w *BotWorkers) HasHealthyWorkers() bool {
	if w == nil {
		return false
	}
	w.mut.Lock()
	defer w.mut.Unlock()
	for _, worker := range w.Bots {
		if worker != nil && worker.IsHealthy() {
			return true
		}
	}
	return false
}

// Snapshot returns a copy of the worker list.
func (w *BotWorkers) Snapshot() []*Worker {
	if w == nil {
		return nil
	}
	w.mut.Lock()
	defer w.mut.Unlock()
	out := make([]*Worker, len(w.Bots))
	copy(out, w.Bots)
	return out
}

// ReportWorkerSuccess marks a worker healthy after a successful call.
func ReportWorkerSuccess(worker *Worker) {
	if worker == nil {
		return
	}
	w := Workers
	if w == nil {
		return
	}
	worker.mu.Lock()
	worker.failures = 0
	worker.unhealthy = false
	worker.mu.Unlock()
	w.setMetric(worker, true)
}

// ReportWorkerFailure records a failure and starts reconnect when needed.
func ReportWorkerFailure(worker *Worker, err error) {
	if worker == nil || Workers == nil {
		return
	}
	worker.mu.Lock()
	worker.failures++
	unhealthy := worker.failures >= 3
	if unhealthy {
		worker.unhealthy = true
	}
	worker.mu.Unlock()
	if unhealthy {
		Workers.setMetric(worker, false)
		if Workers.log != nil {
			Workers.log.Warn("Worker marked unhealthy", zap.Int("worker_id", worker.ID), zap.Error(err))
		}
		Workers.startReconnect(worker)
	}
}

// MarkWorkerUnhealthy immediately removes a worker from rotation.
func MarkWorkerUnhealthy(worker *Worker, err error) {
	if worker == nil || Workers == nil {
		return
	}
	worker.mu.Lock()
	worker.unhealthy = true
	worker.mu.Unlock()
	Workers.setMetric(worker, false)
	if Workers.log != nil {
		Workers.log.Warn("Worker marked unhealthy", zap.Int("worker_id", worker.ID), zap.Error(err))
	}
	Workers.startReconnect(worker)
}

func (w *BotWorkers) startReconnect(worker *Worker) {
	if worker == nil {
		return
	}
	worker.mu.Lock()
	if worker.token == "" || worker.reconnecting {
		worker.mu.Unlock()
		return
	}
	worker.reconnecting = true
	token := worker.token
	id := worker.ID
	stopCh := worker.stopCh
	worker.mu.Unlock()

	go func() {
		backoff := 5 * time.Second
		const maxBackoff = 5 * time.Minute
		for {
			if stopCh != nil {
				select {
				case <-stopCh:
					return
				default:
				}
			}
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-stopCh:
				timer.Stop()
				return
			}
			client, err := startWorker(w.log, token, id)
			if err != nil {
				if w.log != nil {
					w.log.Warn("Worker reconnect failed", zap.Int("worker_id", id), zap.Error(err), zap.Duration("retry_in", backoff))
				}
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			worker.mu.Lock()
			old := worker.Client
			worker.Client = client
			worker.Self = client.Self
			worker.unhealthy = false
			worker.failures = 0
			worker.reconnecting = false
			worker.mu.Unlock()
			if old != nil {
				old.Stop()
			}
			w.setMetric(worker, true)
			if w.log != nil {
				w.log.Info("Worker reconnected", zap.Int("worker_id", id))
			}
			return
		}
	}()
}

// Stop stops all worker clients.
func (w *BotWorkers) Stop() {
	if w == nil {
		return
	}
	for _, worker := range w.Snapshot() {
		worker.Stop()
	}
}

func StartWorkers(log *zap.Logger) (*BotWorkers, error) {
	Workers.Init(log)

	if len(config.ValueOf.MultiTokens) == 0 {
		Workers.log.Sugar().Info("No worker bot tokens provided, skipping worker initialization")
		return Workers, nil
	}
	Workers.log.Sugar().Info("Starting")
	if config.ValueOf.UseSessionFile {
		Workers.log.Sugar().Info("Using session file for workers")
		newpath := filepath.Join(".", "sessions")
		if err := os.MkdirAll(newpath, os.ModePerm); err != nil {
			Workers.log.Error("Failed to create sessions directory", zap.Error(err))
			return nil, err
		}
	}

	var wg sync.WaitGroup
	var successfulStarts int32
	totalBots := len(config.ValueOf.MultiTokens)

	for i := 0; i < totalBots; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			done := make(chan error, 1)
			go func(index int) {
				done <- Workers.Add(ctx, config.ValueOf.MultiTokens[index], index+1)
			}(i)

			select {
			case err := <-done:
				if err != nil {
					Workers.log.Error("Failed to start worker", zap.Int("index", i), zap.Error(err))
				} else {
					atomic.AddInt32(&successfulStarts, 1)
				}
			case <-ctx.Done():
				cancel()
				Workers.log.Error("Timed out starting worker", zap.Int("index", i))
				// Wait for the start attempt to notice the cancelled context and
				// stop its client. It is never added after the deadline.
				go func() {
					<-done
				}()
			}
		}(i)
	}

	wg.Wait()
	Workers.log.Sugar().Infof("Successfully started %d/%d bots", successfulStarts, totalBots)
	if successfulStarts == 0 {
		return Workers, fmt.Errorf("failed to start any worker bots (%d configured)", totalBots)
	}
	return Workers, nil
}

func startWorker(l *zap.Logger, botToken string, index int) (*gotgproto.Client, error) {
	log := l.Named("Worker").Sugar()
	log.Infof("Starting worker with index - %d", index)
	var sessionType sessionMaker.SessionConstructor
	if config.ValueOf.UseSessionFile {
		sessionType = sessionMaker.SqlSession(sqlite.Open(fmt.Sprintf("sessions/worker-%d.session", index)))
	} else {
		sessionType = sessionMaker.SimpleSession()
	}
	client, err := gotgproto.NewClient(
		int(config.ValueOf.ApiID),
		config.ValueOf.ApiHash,
		gotgproto.ClientTypeBot(botToken),
		&gotgproto.ClientOpts{
			Session:          sessionType,
			DisableCopyright: true,
			Middlewares:      GetFloodMiddleware(log.Desugar()),
		},
	)
	if err != nil {
		return nil, err
	}
	return client, nil
}
