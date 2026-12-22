package gobotlibtest

import (
	"sort"
	"sync"
	"time"
)

// FakeClock é um relógio controlável: o tempo só avança com Advance ou Set.
// Implementa gobotlib.Clock e runtime.Clock.
type FakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []*waiter
	changed chan struct{}
}

type waiter struct {
	at time.Time
	ch chan time.Time
}

// Epoch é o instante inicial padrão do FakeClock.
func Epoch() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

// NewFakeClock cria o relógio em Epoch.
func NewFakeClock() *FakeClock { return &FakeClock{now: Epoch(), changed: make(chan struct{})} }

// Now devolve a hora atual do relógio.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After devolve um canal que recebe a hora quando o relógio avançar d.
func (c *FakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := &waiter{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	if d <= 0 {
		w.ch <- c.now
		return w.ch
	}
	c.waiters = append(c.waiters, w)
	c.notify()
	return w.ch
}

func (c *FakeClock) notify() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Advance avança o relógio e dispara os timers vencidos, na ordem.
func (c *FakeClock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

// Set move o relógio para t (nunca para trás) e dispara os timers vencidos.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.Before(c.now) {
		return
	}
	c.now = t
	sort.SliceStable(c.waiters, func(i, j int) bool { return c.waiters[i].at.Before(c.waiters[j].at) })
	rest := c.waiters[:0]
	for _, w := range c.waiters {
		if !w.at.After(t) {
			w.ch <- t
		} else {
			rest = append(rest, w)
		}
	}
	c.waiters = rest
}

// Waiters devolve quantos timers estão pendentes.
func (c *FakeClock) Waiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waiters)
}

// BlockUntil espera, sem relógio real, até haver ao menos n timers pendentes.
// Serve para sincronizar o teste com uma goroutine que chamou After.
func (c *FakeClock) BlockUntil(n int) {
	for {
		c.mu.Lock()
		if len(c.waiters) >= n {
			c.mu.Unlock()
			return
		}
		ch := c.changed
		c.mu.Unlock()
		<-ch
	}
}
