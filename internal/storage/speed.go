package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"
)

const speedWindow = time.Minute

// Rate is how fast an account's objects come down from it and go up to it,
// in bytes a second: 0 for a direction not in use.
type Rate struct{ Down, Up int64 }

// Measured is a Backend that knows how fast its Stores transfer (#615).
type Measured interface {
	Speed() *Speed
}

// Speed measures one account's real transfers over the last minute, down
// and up apart (#615). While a transfer longer than that is under way it
// gives the last speed known. The zero value is ready, and a nil Speed
// measures nothing.
type Speed struct {
	mu   sync.Mutex
	down direction
	up   direction
}

type direction struct {
	samples []transfer
	busy    int
	last    int64
}

type transfer struct {
	began, ended time.Time
	bytes        int64
}

func (speed *Speed) began(up bool) (ended func(moved int64)) {
	if speed == nil {
		return func(int64) {}
	}
	way := &speed.down
	if up {
		way = &speed.up
	}
	start := time.Now()
	speed.mu.Lock()
	defer speed.mu.Unlock()
	way.busy++
	return func(moved int64) {
		speed.mu.Lock()
		defer speed.mu.Unlock()
		way.busy--
		if moved > 0 {
			way.samples = append(way.samples, transfer{start, time.Now(), moved})
		}
	}
}

// Rate is the speed now.
func (speed *Speed) Rate() Rate {
	if speed == nil {
		return Rate{}
	}
	speed.mu.Lock()
	defer speed.mu.Unlock()
	now := time.Now()
	return Rate{Down: speed.down.rate(now), Up: speed.up.rate(now)}
}

func (way *direction) rate(now time.Time) int64 {
	floor := now.Add(-speedWindow)
	way.samples = slices.DeleteFunc(way.samples, func(each transfer) bool { return each.ended.Before(floor) })
	if len(way.samples) == 0 {
		if way.busy == 0 {
			way.last = 0
		}
		return way.last
	}
	var moved float64
	start, end := now, floor
	for _, each := range way.samples {
		share, from := 1.0, each.began
		if from.Before(floor) {
			from = floor
			share = float64(each.ended.Sub(floor)) / float64(each.ended.Sub(each.began))
		}
		moved += share * float64(each.bytes)
		if from.Before(start) {
			start = from
		}
		if each.ended.After(end) {
			end = each.ended
		}
	}
	way.last = int64(math.Round(moved / max(end.Sub(start), time.Second).Seconds()))
	return way.last
}

// Speeds are the Speed of each account, by ID. The zero value is ready.
type Speeds struct {
	mu   sync.Mutex
	each map[string]*Speed
}

// Of is account's Speed.
func (speeds *Speeds) Of(account string) *Speed {
	speeds.mu.Lock()
	defer speeds.mu.Unlock()
	if speeds.each == nil {
		speeds.each = map[string]*Speed{}
	}
	if speeds.each[account] == nil {
		speeds.each[account] = &Speed{}
	}
	return speeds.each[account]
}

// Rates are the accounts transferring now, and how fast.
func (speeds *Speeds) Rates() map[string]Rate {
	speeds.mu.Lock()
	defer speeds.mu.Unlock()
	rates := map[string]Rate{}
	for account, speed := range speeds.each {
		if rate := speed.Rate(); rate != (Rate{}) {
			rates[account] = rate
		}
	}
	return rates
}

// SpeedTestSize is the size of the file a speed test sends.
const SpeedTestSize = 16 << 20

// TestSpeed sends a random file of SpeedTestSize to store, reads it back
// and deletes it, and says how fast each way was (#615).
func TestSpeed(ctx context.Context, store Store) (rate Rate, err error) {
	sent := make([]byte, SpeedTestSize)
	rand.Read(sent)
	began := time.Now()
	ref, err := store.Put(ctx, "speed-test", bytes.NewReader(sent), SpeedTestSize)
	if err != nil {
		return Rate{}, fmt.Errorf("sending: %w", err)
	}
	defer func() {
		if deleteErr := store.Delete(context.WithoutCancel(ctx), ref); deleteErr != nil {
			err = errors.Join(err, fmt.Errorf("deleting the test file: %w", deleteErr))
		}
	}()
	rate.Up = perSecond(time.Since(began))
	began = time.Now()
	got, err := store.Get(ctx, ref, 0, SpeedTestSize)
	if err != nil {
		return Rate{}, fmt.Errorf("reading back: %w", err)
	}
	rate.Down = perSecond(time.Since(began))
	if !bytes.Equal(got, sent) {
		return Rate{}, errors.New("the test file reads back different")
	}
	return rate, nil
}

func perSecond(took time.Duration) int64 {
	return int64(SpeedTestSize / max(took, time.Millisecond).Seconds())
}
