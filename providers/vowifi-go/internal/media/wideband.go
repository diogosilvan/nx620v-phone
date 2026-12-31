// SPDX-License-Identifier: AGPL-3.0-only

package media

import (
	"encoding/binary"
	"fmt"
)

const (
	WideSampleRate    = SampleRate * 2
	WidePCMFrameBytes = PCMFrameBytes * 2
)

// wideCodec is a codec that can decode to, and encode from, 16 kHz PCM frames.
type wideCodec interface{ SetWide(bool) }

// SetWide asks for 16 kHz PCM from codecs that carry it and accepts 16 kHz frames in
// WritePCM. Narrowband codecs still deliver 8 kHz frames: use ResampleFrame.
func (bridge *Bridge) SetWide(wide bool) {
	if bridge == nil {
		return
	}
	bridge.rtpReadMu.Lock()
	defer bridge.rtpReadMu.Unlock()
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	bridge.wide = wide
	if codec, ok := bridge.frames.(wideCodec); ok {
		codec.SetWide(wide)
	}
}

// ResampleFrame converts one 20 ms frame to the wanted size (8 or 16 kHz).
func ResampleFrame(frame []byte, size int) ([]byte, error) {
	switch {
	case len(frame) == size && (size == PCMFrameBytes || size == WidePCMFrameBytes):
		return frame, nil
	case len(frame) == PCMFrameBytes && size == WidePCMFrameBytes:
		samples, err := resample8kTo16kPCM(frame, nil)
		if err != nil {
			return nil, err
		}
		return packSamples(samples), nil
	case len(frame) == WidePCMFrameBytes && size == PCMFrameBytes:
		return resample16kTo8kPCM(unpackSamples(frame, nil), nil)
	default:
		return nil, fmt.Errorf("%w: cannot convert a PCM frame of %d bytes to %d", ErrInvalidConfig, len(frame), size)
	}
}

func wideSamples(pcm []byte, dst []int16) ([]int16, error) {
	if len(pcm) == WidePCMFrameBytes {
		return unpackSamples(pcm, dst), nil
	}
	return resample8kTo16kPCM(pcm, dst)
}

func unpackSamples(pcm []byte, dst []int16) []int16 {
	dst = dst[:0]
	for i := 0; i+1 < len(pcm); i += 2 {
		dst = append(dst, int16(binary.LittleEndian.Uint16(pcm[i:])))
	}
	return dst
}

func packSamples(samples []int16) []byte {
	pcm := make([]byte, len(samples)*2)
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(sample))
	}
	return pcm
}
