// SPDX-License-Identifier: AGPL-3.0-only

package volte

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost/voicehost"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/media"
)

// Card is the sound card. Each call moves one 20 ms frame of 16 kHz, 16-bit mono PCM and
// blocks for as long as the frame lasts; Read and Write run in different goroutines.
type Card interface {
	Open() error
	Read(frame []byte) error
	Write(frame []byte) error
	Close()
}

const (
	queue = 10 // 200 ms: older audio is dropped
	ahead = 3  // frames gathered before speaking, against network jitter
)

type call struct {
	line   *line
	pcm    chan media.PCMFrame
	errs   chan error
	ended  chan struct{}
	stop   chan struct{}
	finish sync.Once
	audio  sync.WaitGroup

	mu  sync.Mutex
	out [][]byte
}

func newCall(l *line) (*call, error) {
	l.mu.Lock()
	last := l.last
	l.mu.Unlock()
	if last != nil {
		select {
		case <-last.ended:
		case <-time.After(3 * time.Second):
			return nil, errors.New("the sound card is still busy")
		}
	}
	if err := l.f.Card.Open(); err != nil {
		l.f.Card.Close()
		return nil, err
	}
	c := &call{line: l, pcm: make(chan media.PCMFrame, queue), errs: make(chan error, 2), ended: make(chan struct{}), stop: make(chan struct{})}
	l.mu.Lock()
	l.last = c
	l.mu.Unlock()
	c.audio.Add(2)
	go c.capture()
	go c.play()
	return c, nil
}

func (c *call) PCM() <-chan media.PCMFrame   { return c.pcm }
func (c *call) Errors() <-chan error         { return c.errs }
func (c *call) RemoteEnded() <-chan struct{} { return c.ended }
func (c *call) closing() bool {
	select {
	case <-c.stop:
		return true
	default:
		return false
	}
}

func (c *call) failed(err error) {
	if !c.closing() {
		select {
		case c.errs <- err:
		default:
		}
	}
}

func (c *call) WritePCM(pcm []byte, _ time.Time) (bool, error) {
	frame, err := media.ResampleFrame(pcm, media.WidePCMFrameBytes)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, append([]byte(nil), frame...))
	if len(c.out) > queue {
		c.out = c.out[len(c.out)-ahead:]
	}
	return true, nil
}

func (c *call) capture() {
	defer c.audio.Done()
	for !c.closing() {
		frame := make([]byte, media.WidePCMFrameBytes)
		if err := c.line.f.Card.Read(frame); err != nil {
			c.failed(err)
			return
		}
		f := media.PCMFrame{Data: frame, CapturedAt: time.Now()}
		select {
		case c.pcm <- f:
		default: // the phone is late: drop the oldest frame
			select {
			case <-c.pcm:
			default:
			}
			select {
			case c.pcm <- f:
			default:
			}
		}
	}
}

// play keeps the card fed: a gap in the phone's audio becomes silence, not a stopped card.
func (c *call) play() {
	defer c.audio.Done()
	silence, speaking := make([]byte, media.WidePCMFrameBytes), false
	for !c.closing() {
		frame := silence
		c.mu.Lock()
		speaking = len(c.out) > 0 && (speaking || len(c.out) >= ahead)
		if speaking {
			frame, c.out = c.out[0], c.out[1:]
		}
		c.mu.Unlock()
		if err := c.line.f.Card.Write(frame); err != nil {
			c.failed(err)
			return
		}
	}
}

// over releases the card and tells the provider that the call is gone.
func (c *call) over() {
	c.finish.Do(func() {
		close(c.stop)
		go func() {
			c.audio.Wait()
			c.line.f.Card.Close()
			close(c.ended)
		}()
	})

}

func (c *call) End(ctx context.Context) (voicehost.DialogInfoResult, error) {
	if err := c.line.hangup(ctx); err != nil {
		return voicehost.DialogInfoResult{}, err
	}
	c.over()
	select { // the next call needs the card
	case <-c.ended:
	case <-ctx.Done():
	}
	c.line.mu.Lock()
	if c.line.call == c {
		c.line.call = nil
	}
	c.line.mu.Unlock()
	return voicehost.DialogInfoResult{Accepted: true, StatusCode: 200}, nil
}

// SendDTMF lets the modem send the key: the network, not the audio, carries it.
func (c *call) SendDTMF(ctx context.Context, signal string, _ int) (string, error) {
	if !final.MatchString(c.line.f.Modem.AT(ctx, "AT+VTS="+signal)) {
		return "", errors.New("the modem refused the key")
	}
	return "modem", nil
}
