package outpost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/roobscoob/writ/internal/api"
)

const (
	maxChunk = 32 << 10
	// maxBuffered is how much unsent output a session may build up before
	// its process is made to wait: nothing runs far ahead of the record.
	maxBuffered    = 4 << 20
	maxBatch       = 1 << 20
	flushEvery     = 200 * time.Millisecond
	heartbeatEvery = 10 * time.Second
	// giveUpAfter is how long the server may be unreachable before the
	// session is killed.
	giveUpAfter = 30 * time.Second
)

var errStopped = errors.New("recording stopped")

// recorder sends one session's events to the server, in order, and passes on
// the server's word to stop.
type recorder struct {
	c   *client
	id  string
	log *slog.Logger

	mu       sync.Mutex
	drained  *sync.Cond // the buffer shrank, or recording stopped
	buf      []api.Event
	bufBytes int
	seq      int64
	closing  bool
	stopped  bool
	dead     bool // nothing more will reach the server
	reason   string

	stop     chan struct{} // closed when the session must end
	wake     chan struct{}
	loopDone chan struct{}
}

func newRecorder(c *client, id string, log *slog.Logger) *recorder {
	r := &recorder{
		c: c, id: id, log: log,
		stop:     make(chan struct{}),
		wake:     make(chan struct{}, 1),
		loopDone: make(chan struct{}),
	}
	r.drained = sync.NewCond(&r.mu)
	go r.loop()
	return r
}

// add records data, waiting while too much is unsent. It fails once the
// session has been stopped for lack of a record.
func (r *recorder) add(kind string, data []byte) error {
	for len(data) > 0 {
		n := min(len(data), maxChunk)
		chunk := slices.Clone(data[:n])
		data = data[n:]
		r.mu.Lock()
		for r.bufBytes > maxBuffered && !r.stopped {
			r.drained.Wait()
		}
		if r.dead {
			r.mu.Unlock()
			return errStopped
		}
		r.seq++
		r.buf = append(r.buf, api.Event{Seq: r.seq, Time: time.Now(), Kind: kind, Data: chunk})
		r.bufBytes += n
		r.mu.Unlock()
		r.poke()
	}
	return nil
}

func (r *recorder) note(text string) { r.add("note", []byte(text)) }

func (r *recorder) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

const lostContact = "lost contact with the writ server"

// halt ends the session for reason. If dead, nothing more can be recorded;
// otherwise what's buffered and still to come is sent.
func (r *recorder) halt(reason string, dead bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead = r.dead || dead
	if !r.stopped {
		r.stopped, r.reason = true, reason
		close(r.stop)
	}
	r.drained.Broadcast()
}

func (r *recorder) stopReason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reason
}

func (r *recorder) loop() {
	defer close(r.loopDone)
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	lastOK := time.Now()
	for {
		select {
		case <-r.wake:
		case <-tick.C:
		}
		r.mu.Lock()
		var batch []api.Event
		size := 0
		for _, e := range r.buf {
			if len(batch) > 0 && size+len(e.Data) > maxBatch {
				break
			}
			batch = append(batch, e)
			size += len(e.Data)
		}
		closing := r.closing
		r.mu.Unlock()

		if len(batch) == 0 {
			if closing {
				return
			}
			if time.Since(lastOK) < heartbeatEvery {
				continue
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		ack, err := r.c.events(ctx, r.id, batch)
		cancel()
		if err != nil {
			var he *httpError
			if errors.As(err, &he) && he.Status < 500 {
				r.log.Error("server refused events", "session", r.id, "err", err)
				r.halt(err.Error(), true)
				return
			}
			if time.Since(lastOK) > giveUpAfter {
				r.log.Error("giving up on the server", "session", r.id, "err", err)
				r.halt(lostContact, true)
				return
			}
			time.Sleep(time.Second)
			continue
		}
		lastOK = time.Now()
		r.mu.Lock()
		r.buf = r.buf[len(batch):]
		r.bufBytes -= size
		r.drained.Broadcast()
		r.mu.Unlock()
		if ack.Stop {
			r.halt(ack.Reason, false)
		}
	}
}

// close sends what's left and ends the session on the server.
func (r *recorder) close(exitStatus *int, reason string) {
	r.mu.Lock()
	r.closing = true
	r.mu.Unlock()
	r.poke()
	select {
	case <-r.loopDone:
	case <-time.After(giveUpAfter):
		r.log.Error("couldn't send the end of a session", "session", r.id)
	}
	if reason == "" {
		reason = r.stopReason()
	}
	for attempt := range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := r.c.end(ctx, r.id, api.EndSession{ExitStatus: exitStatus, Reason: reason})
		cancel()
		if err == nil {
			return
		}
		r.log.Error("ending session", "session", r.id, "attempt", attempt+1, "err", err)
		time.Sleep(2 * time.Second)
	}
}
