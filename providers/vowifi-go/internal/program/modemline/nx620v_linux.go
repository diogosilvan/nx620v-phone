// SPDX-License-Identifier: AGPL-3.0-only

package modemline

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/volte"
)

const (
	rate  = 16000
	frame = rate / 50
)

// The kernel's sound interface, used directly: the program needs no library.

type ctlID struct {
	num      uint32
	iface    int32
	dev, sub uint32
	name     [44]byte
	index    uint32
}

type ctlValue struct {
	id       ctlID
	indirect uint32
	_        uint32
	value    [128]int64
	_        [128]byte
}

type mask [8]uint32
type interval struct{ min, max, bits uint32 }

type hwParams struct {
	flags                                        uint32
	masks                                        [3]mask
	_                                            [5]mask
	intervals                                    [12]interval
	_                                            [9]interval
	rmask, cmask, info, msbits, rateNum, rateDen uint32
	fifo                                         uint64
	_                                            [64]byte
}

type swParams struct {
	tstamp                                                           int32
	step, sleepMin, _                                                uint32
	availMin, xferAlign, start, stop, silenceMin, silenceSize, bound uint64
	proto, tstampType                                                uint32
	_                                                                [56]byte
}

type xfer struct {
	result int64
	buf    unsafe.Pointer
	frames uint64
}

const (
	ctlRead   = 0xC4C85512
	ctlWrite  = 0xC4C85513
	pcmHW     = 0xC2604111
	pcmSW     = 0xC0884113
	pcmPrep   = 0x4140
	pcmStart  = 0x4142
	pcmDrop   = 0x4143
	pcmWrite  = 0x40184150
	pcmRead   = 0x80184151
	channels  = 2
	hwChan    = 10 - 8
	hwRate    = 11 - 8
	hwPeriod  = 13 - 8
	hwPeriods = 15 - 8
)

// The request numbers above carry the size of the structures: a wrong size does not compile.
var (
	_ [1224]byte = [unsafe.Sizeof(ctlValue{})]byte{}
	_ [608]byte  = [unsafe.Sizeof(hwParams{})]byte{}
	_ [136]byte  = [unsafe.Sizeof(swParams{})]byte{}
	_ [24]byte   = [unsafe.Sizeof(xfer{})]byte{}
)

func ioctl(fd int, req uintptr, p unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(p)); e != 0 {
		return e
	}
	return nil
}

func open(path string) (int, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("%s: %w", path, err)
	}
	h := hwParams{rmask: ^uint32(0), info: ^uint32(0)}
	for i := range h.masks {
		for j := range h.masks[i] {
			h.masks[i][j] = ^uint32(0)
		}
	}
	for i := range h.intervals {
		h.intervals[i].max = ^uint32(0)
	}
	one := func(m *mask, bit uint) { *m = mask{}; m[0] = 1 << bit }
	fix := func(i int, v uint32) { h.intervals[i] = interval{v, v, 4} } // 4: whole number
	one(&h.masks[0], 3)                                                 // interleaved read and write
	one(&h.masks[1], 2)                                                 // S16_LE
	one(&h.masks[2], 0)
	fix(hwChan, channels)
	fix(hwRate, rate)
	fix(hwPeriod, frame)
	h.intervals[hwPeriods] = interval{4, 8, 4}
	step := "format"
	if err = ioctl(fd, pcmHW, unsafe.Pointer(&h)); err == nil {
		step = "settings"
		buffer := uint64(h.intervals[17-8].min)
		s := swParams{step: 1, availMin: frame, start: frame * 2, stop: buffer, bound: buffer}
		for s.bound*2 <= 1<<62 {
			s.bound *= 2
		}
		if err = ioctl(fd, pcmSW, unsafe.Pointer(&s)); err == nil {
			step = "prepare"
			err = ioctl(fd, pcmPrep, nil)
		}
	}
	if err != nil {
		syscall.Close(fd)
		return -1, fmt.Errorf("%s, %s: %w", path, step, err)
	}
	return fd, nil
}

// Routes inside the audio chip: the modem's voice to capture device 6, playback device 2 to the modem.
var routes = []string{"UL2_CH1 PCM_2_CAP_CH1", "UL2_CH2 PCM_2_CAP_CH1", "PCM_2_PB_CH1 DL2_CH1"}

type sound struct {
	in, out int
	saved   map[string]int64
}

func newSound() *sound { return &sound{in: -1, out: -1, saved: map[string]int64{}} }

func route(name string, set *int64) (int64, error) {
	fd, err := syscall.Open("/dev/snd/controlC0", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	v := ctlValue{}
	v.id.iface = 2 // mixer
	copy(v.id.name[:43], name)
	if err := ioctl(fd, ctlRead, unsafe.Pointer(&v)); err != nil {
		return 0, err
	}
	old := v.value[0]
	if set != nil {
		v.value[0] = *set
		if err := ioctl(fd, ctlWrite, unsafe.Pointer(&v)); err != nil {
			return old, err
		}
	}
	return old, nil
}

func (s *sound) Open() (err error) {
	on := int64(1)
	for _, r := range routes { // without a route the kernel refuses to open the device
		old, err := route(r, &on)
		if err != nil {
			return fmt.Errorf("audio route %s: %w", r, err)
		}
		s.saved[r] = old
	}
	if s.in, err = open("/dev/snd/pcmC0D6c"); err != nil {
		return err
	}
	if s.out, err = open("/dev/snd/pcmC0D2p"); err != nil {
		return err
	}
	return ioctl(s.in, pcmStart, nil)
}

func (s *sound) Close() {
	for _, fd := range []*int{&s.in, &s.out} {
		if *fd >= 0 {
			_ = ioctl(*fd, pcmDrop, nil)
			syscall.Close(*fd)
			*fd = -1
		}
	}
	for r, old := range s.saved {
		_, _ = route(r, &old)
		delete(s.saved, r)
	}
}

// move passes one whole frame. If the card has no clock it gives up instead of hanging.
func move(fd int, req uintptr, buf []int16) error {
	end := time.Now().Add(time.Second)
	for done := 0; done < len(buf); {
		x := xfer{buf: unsafe.Pointer(&buf[done]), frames: uint64((len(buf) - done) / channels)}
		err := ioctl(fd, req, unsafe.Pointer(&x))
		switch {
		case err == nil:
			done += int(x.result) * channels
		case errors.Is(err, syscall.EPIPE): // the card ran dry or overflowed
			if err := ioctl(fd, pcmPrep, nil); err != nil {
				return err
			}
			if req == pcmRead {
				_ = ioctl(fd, pcmStart, nil)
			}
		case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.EINTR):
			time.Sleep(3 * time.Millisecond)
		default:
			return err
		}
		if time.Now().After(end) {
			return errors.New("the sound card is not running")
		}
	}
	return nil
}

func (s *sound) Read(pcm []byte) error {
	b := make([]int16, len(pcm)/2*channels)
	err := move(s.in, pcmRead, b)
	for i := 0; i < len(pcm)/2; i++ {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(b[i*channels]))
	}
	return err
}

func (s *sound) Write(pcm []byte) error {
	b := make([]int16, len(pcm)/2*channels)
	for i := 0; i < len(pcm)/2; i++ {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2:]))
		b[i*channels], b[i*channels+1] = v, v
	}
	return move(s.out, pcmWrite, b)
}

// router runs the firmware's own tools. No shell is involved.
type router struct{}

func run(ctx context.Context, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out)
}

const cli = "/usr/sbin/mobile_cli"

func (router) AT(ctx context.Context, command string) string {
	return run(ctx, cli, "send_at_cmd", command)
}
func (router) Answer(ctx context.Context) string { return run(ctx, "mipc_wan_cli", "--answer_ringing") }
func (router) Hangup(ctx context.Context) string { return run(ctx, "mipc_wan_cli", "--hangup_all") }

func (router) IMS(ctx context.Context) (bool, error) {
	out := run(ctx, cli, "get_ims_switch")
	switch {
	case strings.Contains(out, "switch is 1"):
		return true, nil
	case strings.Contains(out, "switch is 0"):
		return false, nil
	}
	return false, errors.New("the firmware did not tell the state of VoLTE")
}

func (router) SetIMS(ctx context.Context, on bool) error {
	value := "0"
	if on {
		value = "1"
	}
	// Reading the switch back right away may still give the old value. The reply to the request says
	// whether it was accepted, and the caller waits for the registration.
	if reply := run(ctx, cli, "set_ims_switch", value); !volte.SwitchAccepted(reply, on) {
		return fmt.Errorf("the firmware did not accept the VoLTE switch: %.120q", reply)
	}
	return nil
}

func (router) Voice(ctx context.Context, on bool) (bool, error) {
	was, err := speech(ctx, "11")
	if err != nil {
		return false, err
	}
	want := "0"
	if on {
		want = "1"
	}
	if was != want {
		if _, err = speech(ctx, "0,"+want); err != nil {
			return was == "1", err
		}
		if now, err := speech(ctx, "11"); err != nil || now != want {
			return was == "1", errors.Join(errors.New("the voice path did not change"), err)
		}
	}
	return was == "1", nil
}

// speech talks to the firmware's audio service: "11" asks whether the voice path is on, "0,1" turns it on.
func speech(ctx context.Context, command string) (string, error) {
	type reply struct {
		text string
		err  error
	}
	c := make(chan reply, 1)
	go func() {
		text, err := exchange("/tmp/audio_ctrl_service/speech_flow_upper_", command)
		c <- reply{text, err}
	}()
	select {
	case r := <-c:
		return r.text, r.err
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
	}
	return "", errors.New("the audio service did not reply")
}

func exchange(path, command string) (string, error) {
	w, err := os.OpenFile(path+"rcv", os.O_WRONLY, 0)
	if err != nil {
		return "", err
	}
	defer w.Close()
	r, err := os.OpenFile(path+"send", os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if _, err = w.WriteString(command); err != nil {
		return "", err
	}
	b := make([]byte, 64)
	n, err := r.Read(b)
	return strings.Trim(string(b[:n]), "\x00\n "), err
}

func hardware() (volte.Modem, volte.Card) { return router{}, newSound() }
